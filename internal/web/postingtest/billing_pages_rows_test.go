package postingtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/router"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// pagesEnv drives every billing, asset, banking and tax page over a live
// httptest server, so routing, JSON decoding, auth, leases and transactions
// all run as they do in production.
type pagesEnv struct {
	*bankRecTestEnv
	server *httptest.Server
	base   string

	bankAccount     *core.Record
	payable         *core.Record
	expense         *core.Record
	assetAccount    *core.Record
	accumAccount    *core.Record
	depExpense      *core.Record
	taxPayable      *core.Record
	income          *core.Record
	vendorA         *core.Record
	vendorB         *core.Record
	employee        *core.Record
	customer        *core.Record
	agency          *core.Record
	assetsCreated   int64
	taxAgencySeq    int64
	reviewImportSeq int64
}

func newPagesEnv(t *testing.T) *pagesEnv {
	t.Helper()
	env := newBankRecTestEnv(t)
	p := &pagesEnv{bankRecTestEnv: env, base: "/api/lineledger/companies/juniper-co"}
	p.bankAccount = env.insertAccount(env.company, 7001, "1000", "Chequing", "asset", "bank", "debit", "")
	env.insertAccount(env.company, 7010, "1010", "Savings", "asset", "bank", "debit", "")
	p.payable = env.insertAccount(env.company, 7002, "2000", "Payables", "liability", "accounts_payable", "credit", "")
	p.payable.Set("is_system", true)
	if err := env.app.Save(p.payable); err != nil {
		t.Fatal(err)
	}
	p.expense = env.insertAccount(env.company, 7003, "5000", "Supplies", "expense", "expense", "debit", "")
	p.assetAccount = env.insertAccount(env.company, 7004, "1500", "Equipment", "asset", "fixed_asset", "debit", "")
	p.accumAccount = env.insertAccount(env.company, 7005, "1510", "Accumulated depreciation", "asset", "fixed_asset", "credit", "")
	p.depExpense = env.insertAccount(env.company, 7006, "6500", "Depreciation expense", "expense", "expense", "debit", "")
	p.taxPayable = env.insertAccount(env.company, 7007, "2100", "Sales tax payable", "liability", "tax_payable", "credit", "")
	reimbPayable := env.insertAccount(env.company, 7009, "2300", "Employee Reimbursements Payable", "liability", "current_liability", "credit", "")
	reimbPayable.Set("is_system", true)
	if err := env.app.Save(reimbPayable); err != nil {
		t.Fatal(err)
	}
	p.income = env.insertAccount(env.company, 7008, "4000", "Sales", "income", "income", "credit", "")
	ar := env.insertAccount(env.company, 7011, "1100", "Accounts receivable", "asset", "accounts_receivable", "debit", "")
	ar.Set("is_system", true)
	if err := env.app.Save(ar); err != nil {
		t.Fatal(err)
	}
	p.vendorA = p.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 7101, "company": env.company.Id, "display_name": "Paper Co",
		"is_vendor": true, "is_active": true,
	})
	p.vendorB = p.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 7102, "company": env.company.Id, "display_name": "Ink Co",
		"is_vendor": true, "is_active": true,
	})
	p.employee = p.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 7103, "company": env.company.Id, "display_name": "Pat Employee",
		"is_employee": true, "is_active": true,
	})
	p.customer = p.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 7104, "company": env.company.Id, "display_name": "Acme Customer",
		"is_customer": true, "is_active": true, "email": "acme@example.test",
	})
	p.server = httptest.NewServer(env.mux)
	t.Cleanup(p.server.Close)
	return p
}

func (p *pagesEnv) do(t *testing.T, method, path, body, token string, want int) (int, []byte) {
	t.Helper()
	status, data, _ := p.doHeaders(t, method, path, body, token, nil, want)
	return status, data
}

func (p *pagesEnv) doHeaders(t *testing.T, method, path, body, token string, headers map[string]string, want int) (int, []byte, http.Header) {
	t.Helper()
	req, err := http.NewRequest(method, p.server.URL+path, bytes.NewBufferString(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	res, err := p.server.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(res.Body); err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != want {
		t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, res.StatusCode, want, buf.String())
	}
	return res.StatusCode, buf.Bytes(), res.Header
}

func decodeJSON[T any](t *testing.T, data []byte) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("decode %s: %v", string(data), err)
	}
	return out
}

func (p *pagesEnv) createBill(t *testing.T, contactID int64, number, date string, cents ledger.Cents, post bool) ledger.BillResult {
	t.Helper()
	_, data := p.do(t, http.MethodPost, p.base+"/bills", fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": %q,
		"bill_date": %q, "due_date": %q,
		"lines": [{"account_id": 7003, "description": "Supplies", "quantity": "1", "unit_price_cents": %d}]
	}`, contactID, number, date, date, cents), p.ownerTok, http.StatusCreated)
	bill := decodeJSON[ledger.BillResult](t, data)
	if post {
		_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
		bill = decodeJSON[ledger.BillResult](t, data)
	}
	return bill
}

// TestWebBillPaymentCreditSummaryRow covers PA-12: the pay-bills form's
// available-credit panel is the gap between the vendor's open bills and their
// true GL AP balance, floored at zero and omitted when there is no credit.
func TestWebBillPaymentCreditSummaryRow(t *testing.T) {
	p := newPagesEnv(t)
	contactID := p.vendorA.GetInt64("public_id")
	p.createBill(t, contactID, "PANEL-1", "2026-05-01", 10000, true)

	_, data := p.do(t, http.MethodPost, p.base+"/vendor-credits", fmt.Sprintf(`{
		"contact_id":%d,"vendor_credit_no":"VC-PANEL","vendor_credit_date":"2026-05-02",
		"lines":[{"account_id":7003,"description":"Returned","quantity":"1","unit_price_cents":3000}]
	}`, contactID), p.ownerTok, http.StatusCreated)
	credit := decodeJSON[ledger.VendorCreditResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/vendor-credits/%d/actions/post", p.base, credit.ID), "", p.ownerTok, http.StatusOK)

	type creditSummary struct {
		CreditCents    int64 `json:"credit_cents"`
		OpenBillsCents int64 `json:"open_bills_cents"`
		NetCents       int64 `json:"net_cents"`
	}
	var options struct {
		Credit *creditSummary `json:"credit_summary"`
	}
	if err := json.Unmarshal(p.doJSON(http.MethodGet,
		fmt.Sprintf("%s/bill-payments/options?role=vendor&contact_id=%d", p.base, contactID),
		"", p.ownerTok, http.StatusOK).Body.Bytes(), &options); err != nil {
		t.Fatal(err)
	}
	if options.Credit == nil || options.Credit.CreditCents != 3000 ||
		options.Credit.OpenBillsCents != 10000 || options.Credit.NetCents != 7000 {
		t.Fatalf("credit summary = %+v", options.Credit)
	}

	// A vendor with no open credit and no AP balance gets no panel.
	var empty struct {
		Credit *creditSummary `json:"credit_summary"`
	}
	if err := json.Unmarshal(p.doJSON(http.MethodGet,
		fmt.Sprintf("%s/bill-payments/options?role=vendor&contact_id=%d", p.base, p.vendorB.GetInt64("public_id")),
		"", p.ownerTok, http.StatusOK).Body.Bytes(), &empty); err != nil {
		t.Fatal(err)
	}
	if empty.Credit != nil {
		t.Fatalf("credit summary for a clean vendor = %+v", empty.Credit)
	}
}

func TestWebBillPaymentOptionsIncludeMoreThan500OpenBills(t *testing.T) {
	p := newPagesEnv(t)
	for i := range 501 {
		p.saveRecord(ledger.CollectionBills, map[string]any{
			"company": p.company.Id, "contact": p.vendorA.Id, "public_id": 10000 + i,
			"bill_no": fmt.Sprintf("Bulk-%03d", i), "bill_date": "2026-05-01", "due_date": "2026-05-15",
			"bill_type": "vendor", "status": "posted", "total_cents": 100,
		})
	}
	res := p.doJSON(http.MethodGet, fmt.Sprintf("%s/bill-payments/options?role=vendor&contact_id=%d",
		p.base, p.vendorA.GetInt64("public_id")), "", p.ownerTok, http.StatusOK)
	var options struct {
		OpenBills []struct {
			ID int64 `json:"id"`
		} `json:"open_bills"`
		Credit *struct {
			OpenBillsCents int64 `json:"open_bills_cents"`
		} `json:"credit_summary"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &options); err != nil {
		t.Fatal(err)
	}
	if len(options.OpenBills) != 501 || options.Credit == nil || options.Credit.OpenBillsCents != 50100 {
		t.Fatalf("open bills = %d, credit summary = %+v", len(options.OpenBills), options.Credit)
	}
}

func TestWebBillPaymentPayeeSearchCountsAllMatchingContacts(t *testing.T) {
	p := newPagesEnv(t)
	for i := range 1001 {
		p.saveRecord(ledger.CollectionContacts, map[string]any{
			"company": p.company.Id, "public_id": 10000 + i, "display_name": fmt.Sprintf("Shared vendor %04d", i),
			"is_vendor": true, "is_active": true,
		})
	}
	p.do(t, http.MethodPost, p.base+"/bill-payments", `{
		"contact_id":11000,"payment_type":"vendor","payment_no":"PAY-SEARCH",
		"payment_date":"2026-05-01","paid_from_account_id":7001,"amount_cents":10,"post":true
	}`, p.ownerTok, http.StatusOK)
	res := p.doJSON(http.MethodGet, p.base+"/bill-payments?q=Shared+vendor", "", p.ownerTok, http.StatusOK)
	var page struct {
		Items []struct {
			PaymentNo string `json:"payment_no"`
		} `json:"items"`
		Meta struct {
			Total int64 `json:"total"`
		} `json:"meta"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if page.Meta.Total != 1 || len(page.Items) != 1 || page.Items[0].PaymentNo != "PAY-SEARCH" {
		t.Fatalf("payments matching common payee name = %+v", page)
	}
}

func (p *pagesEnv) postEntry(t *testing.T, date string, debitAcc, creditAcc int64, cents ledger.Cents, memo string) (int64, map[int64]int64) {
	t.Helper()
	return p.bankRecTestEnv.postEntry(p.company, date, debitAcc, creditAcc, cents, memo)
}

func ledgerRecord(t *testing.T, app core.App, collection string, publicID int64) *core.Record {
	t.Helper()
	rec, err := app.FindFirstRecordByFilter(collection, "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		t.Fatalf("find %s %d: %v", collection, publicID, err)
	}
	return rec
}

// TestWebBillsIndexRow proves the bills list's 25-row pagination, status and
// search filters, sort order and section isolation over HTTP.
func TestWebBillsIndexRow(t *testing.T) {
	p := newPagesEnv(t)
	for i := 0; i < 30; i++ {
		status := "draft"
		bill := p.createBill(t, p.vendorA.GetInt64("public_id"), fmt.Sprintf("B-%03d", i), fmt.Sprintf("2026-05-%02d", i%28+1), 1000+ledger.Cents(i), false)
		if i < 7 {
			p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
			status = "posted"
		}
		_ = status
	}
	var page struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			Total      int `json:"total"`
			TotalPages int `json:"total_pages"`
		} `json:"meta"`
	}
	_, data := p.do(t, http.MethodGet, p.base+"/bills", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			Total      int `json:"total"`
			TotalPages int `json:"total_pages"`
		} `json:"meta"`
	}](t, data)
	if len(page.Items) != 25 || page.Meta.Total != 30 || page.Meta.TotalPages != 2 || page.Meta.PerPage != 25 {
		t.Fatalf("page 1 = %d items, meta=%+v", len(page.Items), page.Meta)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bills?page=2", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			Total      int `json:"total"`
			TotalPages int `json:"total_pages"`
		} `json:"meta"`
	}](t, data)
	if len(page.Items) != 5 || page.Meta.Page != 2 {
		t.Fatalf("page 2 = %d items, meta=%+v", len(page.Items), page.Meta)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bills?status=posted", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			Total      int `json:"total"`
			TotalPages int `json:"total_pages"`
		} `json:"meta"`
	}](t, data)
	if page.Meta.Total != 7 || len(page.Items) != 7 {
		t.Fatalf("posted filter = %d/%d", len(page.Items), page.Meta.Total)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bills?q=B-029&sort=bill_no&dir=asc", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Page       int `json:"page"`
			PerPage    int `json:"per_page"`
			Total      int `json:"total"`
			TotalPages int `json:"total_pages"`
		} `json:"meta"`
	}](t, data)
	if page.Meta.Total != 1 || page.Items[0]["bill_no"] != "B-029" {
		t.Fatalf("search = %+v", page)
	}
	// A Customers-only member may not open the Vendors list.
	_, customerToken := p.createStaffMember(p.company, "Customer Clerk", "bills-customer@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	p.do(t, http.MethodGet, p.base+"/bills", "", customerToken, http.StatusForbidden)
}

// TestWebBillsShowRow proves the bill detail, exact loaded money, posting and
// partial/paid state transitions.
func TestWebBillsShowRow(t *testing.T) {
	p := newPagesEnv(t)
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "SHOW-1", "2026-05-01", 12345, false)
	_, data := p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/%d", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	detail := decodeJSON[ledger.BillResult](t, data)
	if detail.TotalCents != 12345 || detail.Status != "draft" || detail.Lines[0].UnitPriceCents != 12345 {
		t.Fatalf("draft detail = %+v", detail)
	}
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	posted := decodeJSON[ledger.BillResult](t, data)
	if posted.Status != "posted" || posted.JournalEntryID == 0 {
		t.Fatalf("posted = %+v", posted)
	}
	entry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, posted.JournalEntryID)
	lines, err := p.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry}", "public_id", 20, 0,
		dbx.Params{"company": p.company.Id, "entry": entry.Id})
	if err != nil || len(lines) != 2 {
		t.Fatalf("journal lines = %d err=%v", len(lines), err)
	}
	var debit, credit ledger.Cents
	for _, line := range lines {
		debit += ledger.Cents(line.GetInt64("debit_cents"))
		credit += ledger.Cents(line.GetInt64("credit_cents"))
	}
	if debit != 12345 || credit != 12345 {
		t.Fatalf("journal debit=%d credit=%d", debit, credit)
	}
	// Pay half, then the rest, and watch the status move partial -> paid.
	p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-10",
		"paid_from_account_id": 7001, "amount_cents": 5000, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 5000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/%d", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	partial := decodeJSON[ledger.BillResult](t, data)
	if partial.Status != "partial" || partial.AmountPaidCents != 5000 || partial.BalanceCents != 7345 {
		t.Fatalf("partial = %+v", partial)
	}
	p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-11",
		"paid_from_account_id": 7001, "amount_cents": 7345, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 7345}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/%d", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	paid := decodeJSON[ledger.BillResult](t, data)
	if paid.Status != "paid" || paid.BalanceCents != 0 || paid.AmountPaidCents != 12345 {
		t.Fatalf("paid = %+v", paid)
	}
}

// TestWebBillsCreateRow proves every create field, validation message and the
// exact draft money saved through HTTP.
func TestWebBillsCreateRow(t *testing.T) {
	p := newPagesEnv(t)
	body := fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": "CREATE-1", "vendor_reference": "VR-9",
		"bill_date": "2026-06-01", "due_date": "2026-06-30", "memo": "Monthly supplies",
		"lines": [{"account_id": 7003, "description": "Paper", "quantity": "2", "unit_price_cents": 1500}]
	}`, p.vendorA.GetInt64("public_id"))
	_, data := p.do(t, http.MethodPost, p.base+"/bills", body, p.ownerTok, http.StatusCreated)
	created := decodeJSON[ledger.BillResult](t, data)
	if created.BillNo != "CREATE-1" || created.VendorReference != "VR-9" || created.TotalCents != 3000 ||
		created.Lines[0].Quantity != "2" || created.Lines[0].UnitPriceCents != 1500 {
		t.Fatalf("created = %+v", created)
	}
	if _, err := p.app.FindFirstRecordByFilter(ledger.CollectionBills,
		"company = {:company} && public_id = {:id} && total_cents = 3000 && memo = 'Monthly supplies'",
		dbx.Params{"company": p.company.Id, "id": created.ID}); err != nil {
		t.Fatalf("reload created bill: %v", err)
	}
	// A period-locked date is refused when the draft posts, with the Laravel message.
	p.company.Set("lock_date", "2026-06-15")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/bills", fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": "LOCKED-1", "bill_date": "2026-06-10",
		"due_date": "2026-06-30", "lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 100}]
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	lockedBill := decodeJSON[ledger.BillResult](t, data)
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", p.base, lockedBill.ID), "", p.ownerTok, http.StatusLocked)
	if !strings.Contains(string(data), "locked") {
		t.Fatalf("lock message = %s", data)
	}
	// Duplicate bill number is a conflict, not a silent overwrite.
	p.company.Set("lock_date", "")
	_ = p.app.Save(p.company)
	p.do(t, http.MethodPost, p.base+"/bills", fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": "CREATE-1", "bill_date": "2026-06-02",
		"due_date": "2026-06-30", "lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 100}]
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusConflict)
	// A zero-line bill is invalid.
	p.do(t, http.MethodPost, p.base+"/bills", fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": "EMPTY", "bill_date": "2026-06-02",
		"due_date": "2026-06-30", "lines": []
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusBadRequest)
}

// TestWebBillsEditRow proves a draft edit honours the holder's lease and
// refuses another member, then reloads the exact new money.
func TestWebBillsEditRow(t *testing.T) {
	p := newPagesEnv(t)
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "EDIT-1", "2026-05-01", 1000, false)
	record := ledgerRecord(t, p.app, ledger.CollectionBills, bill.ID)
	editor, _ := p.createStaffMember(p.company, "Editor", "bills-editor@example.test", auth.RoleOwner, nil)
	lock, err := editlock.New(p.policy, nil).Acquire(p.app, editor.Id, p.company.Id, editlock.ResourceBills, record.Id, false)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": "EDIT-1", "bill_date": "2026-05-01",
		"due_date": "2026-05-20", "memo": "Edited",
		"lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 2500}]
	}`, p.vendorA.GetInt64("public_id"))
	p.do(t, http.MethodPut, fmt.Sprintf("%s/bills/%d", p.base, bill.ID), body, p.ownerTok, http.StatusLocked)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, lock.Token); err != nil {
		t.Fatal(err)
	}
	_, data := p.do(t, http.MethodPut, fmt.Sprintf("%s/bills/%d", p.base, bill.ID), body, p.ownerTok, http.StatusOK)
	edited := decodeJSON[ledger.BillResult](t, data)
	if edited.TotalCents != 2500 || edited.Memo != "Edited" {
		t.Fatalf("edited = %+v", edited)
	}
}

// TestWebBillPaymentsIndexRow proves the list's filters, pagination, sort and
// exact row shape over HTTP.
func TestWebBillPaymentsIndexRow(t *testing.T) {
	p := newPagesEnv(t)
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "PAY-IDX", "2026-05-01", 10000, true)
	for i := 0; i < 28; i++ {
		p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
			"contact_id": %d, "payment_type": "vendor", "payment_no": "PAY-IDX-%03d",
			"payment_date": "2026-05-%02d", "paid_from_account_id": 7001,
			"amount_cents": 10, "post": true
		}`, p.vendorA.GetInt64("public_id"), i, i%28+1), p.ownerTok, http.StatusOK)
	}
	var page struct {
		Items []struct {
			ID           int64  `json:"id"`
			PaymentNo    string `json:"payment_no"`
			ContactName  string `json:"contact_name"`
			AmountCents  int64  `json:"amount_cents"`
			Status       string `json:"status"`
			PaymentDate  string `json:"payment_date"`
			PaymentType  string `json:"payment_type"`
			PaidFromName string `json:"paid_from_account_name"`
		} `json:"items"`
		Meta struct {
			Total int `json:"total"`
			Page  int `json:"page"`
		} `json:"meta"`
	}
	_, data := p.do(t, http.MethodGet, p.base+"/bill-payments", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []struct {
			ID           int64  `json:"id"`
			PaymentNo    string `json:"payment_no"`
			ContactName  string `json:"contact_name"`
			AmountCents  int64  `json:"amount_cents"`
			Status       string `json:"status"`
			PaymentDate  string `json:"payment_date"`
			PaymentType  string `json:"payment_type"`
			PaidFromName string `json:"paid_from_account_name"`
		} `json:"items"`
		Meta struct {
			Total int `json:"total"`
			Page  int `json:"page"`
		} `json:"meta"`
	}](t, data)
	if page.Meta.Total != 28 || len(page.Items) != 25 || page.Items[0].ContactName != "Paper Co" ||
		page.Items[0].PaymentNo != "PAY-IDX-027" || page.Items[24].PaymentNo != "PAY-IDX-003" ||
		page.Items[0].PaymentType != "vendor" {
		t.Fatalf("list = %d/%d first=%+v", len(page.Items), page.Meta.Total, page.Items[0])
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bill-payments?q=PAY-IDX-027&sort=payment_no&dir=desc", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []struct {
			ID           int64  `json:"id"`
			PaymentNo    string `json:"payment_no"`
			ContactName  string `json:"contact_name"`
			AmountCents  int64  `json:"amount_cents"`
			Status       string `json:"status"`
			PaymentDate  string `json:"payment_date"`
			PaymentType  string `json:"payment_type"`
			PaidFromName string `json:"paid_from_account_name"`
		} `json:"items"`
		Meta struct {
			Total int `json:"total"`
			Page  int `json:"page"`
		} `json:"meta"`
	}](t, data)
	if page.Meta.Total != 1 || page.Items[0].PaymentNo != "PAY-IDX-027" || page.Items[0].Status != "posted" {
		t.Fatalf("search = %+v", page)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bill-payments?q=Paper+Co", "", p.ownerTok, http.StatusOK)
	byPayee := decodeJSON[struct {
		Items []struct {
			ContactName string `json:"contact_name"`
		} `json:"items"`
		Meta struct {
			Total int `json:"total"`
		} `json:"meta"`
	}](t, data)
	if byPayee.Meta.Total != 28 || byPayee.Items[0].ContactName != "Paper Co" {
		t.Fatalf("payee search = %+v", byPayee)
	}
	// The open-bill option payload carries only the remaining supplier balance.
	_, data = p.do(t, http.MethodGet, p.base+"/bill-payments/options?contact_id="+fmt.Sprintf("%d", p.vendorA.GetInt64("public_id")), "", p.ownerTok, http.StatusOK)
	var options struct {
		Contacts []map[string]any `json:"contacts"`
		Accounts []map[string]any `json:"accounts"`
		Bills    []map[string]any `json:"open_bills"`
	}
	options = decodeJSON[struct {
		Contacts []map[string]any `json:"contacts"`
		Accounts []map[string]any `json:"accounts"`
		Bills    []map[string]any `json:"open_bills"`
	}](t, data)
	if len(options.Contacts) != 2 || len(options.Accounts) < 1 || len(options.Bills) != 1 || options.Bills[0]["bill_id"].(float64) != float64(bill.ID) {
		t.Fatalf("options = %+v", options)
	}
	// The Employees-only member cannot open the Vendors page.
	_, employeeToken := p.createStaffMember(p.company, "Employee Clerk", "bp-employee@example.test", auth.RoleCustom, []string{string(auth.SectionEmployees)})
	p.do(t, http.MethodGet, p.base+"/bill-payments", "", employeeToken, http.StatusForbidden)
}

// TestWebBillPaymentsCreateRow proves create-and-post books the exact payable
// and bank legs, updates the aging, and gates employee reimbursements as
// Laravel's Vendors page does.
func TestWebBillPaymentsCreateRow(t *testing.T) {
	p := newPagesEnv(t)
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "BP-CREATE", "2026-05-01", 10000, true)
	_, data := p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_no": "PAY-CREATE-1",
		"payment_date": "2026-05-10", "paid_from_account_id": 7001, "reference": "CHQ 55",
		"memo": "Pay paper", "amount_cents": 4000, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 4000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	payment := decodeJSON[ledger.BillPaymentResult](t, data)
	if payment.Status != "posted" || payment.JournalEntryID == 0 || payment.AmountCents != 4000 || payment.Reference != "CHQ 55" {
		t.Fatalf("payment = %+v", payment)
	}
	entry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, payment.JournalEntryID)
	var debit, credit ledger.Cents
	lines, _ := p.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "public_id", 20, 0, dbx.Params{"entry": entry.Id})
	for _, line := range lines {
		debit += ledger.Cents(line.GetInt64("debit_cents"))
		credit += ledger.Cents(line.GetInt64("credit_cents"))
	}
	if debit != 4000 || credit != 4000 {
		t.Fatalf("payment journal debit=%d credit=%d", debit, credit)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/reports/aging?kind=payable&as_of=2026-05-31", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"total_cents":6000`) {
		t.Fatalf("aging = %s", data)
	}
	// An employee reimbursement bill may be paid from the Vendors bill-payment
	// page with payment_type employee_reimbursement, exactly like Laravel.
	_, data = p.do(t, http.MethodPost, p.base+"/reimbursements", fmt.Sprintf(`{
		"contact_id": %d, "bill_no": "REIM-1", "bill_date": "2026-05-01", "due_date": "2026-05-20",
		"lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 2500}]
	}`, p.employee.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	reimbursement := decodeJSON[ledger.BillResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/reimbursements/%d/actions/post", p.base, reimbursement.ID), "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "employee_reimbursement", "payment_date": "2026-05-21",
		"paid_from_account_id": 7001, "amount_cents": 2500, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 2500}]
	}`, p.employee.GetInt64("public_id"), reimbursement.ID), p.ownerTok, http.StatusOK)
	reimbursed := decodeJSON[ledger.BillPaymentResult](t, data)
	if reimbursed.PaymentType != "employee_reimbursement" || reimbursed.Status != "posted" {
		t.Fatalf("reimbursement payment = %+v", reimbursed)
	}
	// A customer cannot be paid as a vendor.
	p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-21",
		"paid_from_account_id": 7001, "amount_cents": 100, "post": true
	}`, p.customer.GetInt64("public_id")), p.ownerTok, http.StatusBadRequest)
}

// TestWebBillPaymentsEditRow proves a posted payment can be re-saved through
// its lease, reposts the same entry and voids back to the bills.
func TestWebBillPaymentsEditRow(t *testing.T) {
	p := newPagesEnv(t)
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "BP-EDIT", "2026-05-01", 9000, true)
	_, data := p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-10",
		"paid_from_account_id": 7001, "amount_cents": 4000, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 4000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	payment := decodeJSON[ledger.BillPaymentResult](t, data)
	record := ledgerRecord(t, p.app, ledger.CollectionBillPayments, payment.ID)
	editor, _ := p.createStaffMember(p.company, "Payment Editor", "bp-editor@example.test", auth.RoleOwner, nil)
	lock, err := editlock.New(p.policy, nil).Acquire(p.app, editor.Id, p.company.Id, editlock.ResourceBillPayments, record.Id, false)
	if err != nil {
		t.Fatal(err)
	}
	update := fmt.Sprintf(`{
		"id": %d, "contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-10",
		"paid_from_account_id": 7001, "amount_cents": 6000,
		"applications": [{"bill_id": %d, "amount_cents": 6000}]
	}`, payment.ID, p.vendorA.GetInt64("public_id"), bill.ID)
	p.do(t, http.MethodPost, p.base+"/bill-payments", update, p.ownerTok, http.StatusLocked)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, lock.Token); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/bill-payments", update, p.ownerTok, http.StatusOK)
	edited := decodeJSON[ledger.BillPaymentResult](t, data)
	if edited.AmountCents != 6000 || edited.JournalEntryID != payment.JournalEntryID {
		t.Fatalf("edited = %+v", edited)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/void", p.base, payment.ID), "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/%d", p.base, bill.ID), "", p.ownerTok, http.StatusOK)
	reopened := decodeJSON[ledger.BillResult](t, data)
	if reopened.Status != "posted" || reopened.AmountPaidCents != 0 {
		t.Fatalf("reopened bill = %+v", reopened)
	}
}

// TestWebBillPaymentsShowRow proves the detail applications and printable
// cheque path.
func TestWebBillPaymentsShowRow(t *testing.T) {
	p := newPagesEnv(t)
	method := p.saveRecord("payment_methods", map[string]any{
		"public_id": 7200, "company": p.company.Id, "name": "Cheque", "is_cheque": true, "is_active": true,
	})
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "BILL-/2", "2026-05-01", 88888, true)
	_, data := p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-10",
		"paid_from_account_id": 7001, "payment_method_id": %d, "reference": "CHQ-77", "amount_cents": 88888, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 88888}]
	}`, p.vendorA.GetInt64("public_id"), method.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	payment := decodeJSON[ledger.BillPaymentResult](t, data)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bill-payments/%d", p.base, payment.ID), "", p.ownerTok, http.StatusOK)
	type application struct {
		BillID      int64  `json:"bill_id"`
		BillNo      string `json:"bill_no"`
		AmountCents int64  `json:"amount_cents"`
	}
	detail := decodeJSON[struct {
		ContactName  string        `json:"contact_name"`
		Applications []application `json:"applications"`
	}](t, data)
	if detail.ContactName != "Paper Co" || len(detail.Applications) != 1 ||
		detail.Applications[0] != (application{bill.ID, bill.BillNo, 88888}) {
		t.Fatalf("applied payment detail = %s", data)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-11",
		"paid_from_account_id": 7001, "amount_cents": 88888, "post": true
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusOK)
	unapplied := decodeJSON[ledger.BillPaymentResult](t, data)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bill-payments/%d", p.base, unapplied.ID), "", p.ownerTok, http.StatusOK)
	if got := decodeJSON[struct{ Applications []application }](t, data).Applications; got == nil || len(got) != 0 {
		t.Fatalf("unapplied payment detail = %s", data)
	}
	type appliedPayment struct {
		ID          int64  `json:"payment_id"`
		Number      string `json:"payment_no"`
		Date        string `json:"payment_date"`
		AmountCents int64  `json:"amount_cents"`
	}
	billPath := fmt.Sprintf("%s/bills/%d", p.base, bill.ID)
	_, data = p.do(t, http.MethodGet, billPath, "", p.ownerTok, http.StatusOK)
	got := decodeJSON[struct {
		AppliedPayments []appliedPayment `json:"applied_payments"`
	}](t, data).AppliedPayments
	if len(got) != 1 || got[0] != (appliedPayment{payment.ID, payment.PaymentNo, payment.PaymentDate, 88888}) {
		t.Fatalf("bill applied payments = %s", data)
	}
	status, pdf, header := p.doHeaders(t, http.MethodGet, fmt.Sprintf("%s/bill-payments/%d/print-cheque", p.base, payment.ID), "", p.ownerTok, nil, http.StatusOK)
	if status != http.StatusOK || !bytes.HasPrefix(pdf, []byte("%PDF-")) || !strings.Contains(header.Get("Content-Type"), "application/pdf") {
		t.Fatalf("cheque print status=%d type=%s body=%q", status, header.Get("Content-Type"), pdf[:min(10, len(pdf))])
	}
	// Per-company stock calibration changes the rendered cheque, not just the
	// stored settings.
	p.company.Set("cheque_offset_x", 12)
	p.company.Set("cheque_offset_y", -6)
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	_, shifted, _ := p.doHeaders(t, http.MethodGet, fmt.Sprintf("%s/bill-payments/%d/print-cheque", p.base, payment.ID), "", p.ownerTok, nil, http.StatusOK)
	if bytes.Equal(pdf, shifted) {
		t.Fatal("cheque offsets did not change the rendered PDF")
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/void", p.base, payment.ID), "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, billPath, "", p.ownerTok, http.StatusOK)
	if got := decodeJSON[struct {
		AppliedPayments []appliedPayment `json:"applied_payments"`
	}](t, data).AppliedPayments; got == nil || len(got) != 0 {
		t.Fatalf("bill shows voided payment: %s", data)
	}

}

// TestWebBillPaymentsBatchRow proves one payment per supplier and that two
// batches over the same bill cannot both win.
func TestWebBillPaymentsBatchRow(t *testing.T) {
	p := newPagesEnv(t)
	billA := p.createBill(t, p.vendorA.GetInt64("public_id"), "BATCH-A", "2026-05-01", 5000, true)
	billB := p.createBill(t, p.vendorB.GetInt64("public_id"), "BATCH-B", "2026-05-01", 6000, true)
	body := fmt.Sprintf(`{
		"payment_date": "2026-05-11", "paid_from_account_id": 7001, "memo": "Batch",
		"rows": [{"bill_id": %d, "amount_cents": 5000}, {"bill_id": %d, "amount_cents": 6000}]
	}`, billA.ID, billB.ID)
	_, data := p.do(t, http.MethodPost, p.base+"/bill-payments/batch", body, p.ownerTok, http.StatusCreated)
	var batch struct {
		Count    int                        `json:"count"`
		Payments []ledger.BillPaymentResult `json:"payments"`
	}
	if err := json.Unmarshal(data, &batch); err != nil {
		t.Fatal(err)
	}
	if batch.Count != 2 || len(batch.Payments) != 2 {
		t.Fatalf("batch = %+v", batch)
	}
	for _, payment := range batch.Payments {
		if payment.Status != "posted" || payment.AmountCents <= 0 {
			t.Fatalf("batch payment = %+v", payment)
		}
	}
	// Two concurrent batches over the same fully-paid bill: exactly one wins.
	billC := p.createBill(t, p.vendorA.GetInt64("public_id"), "BATCH-RACE", "2026-05-01", 3000, true)
	race := fmt.Sprintf(`{"payment_date":"2026-05-12","paid_from_account_id":7001,"rows":[{"bill_id":%d,"amount_cents":3000}]}`, billC.ID)
	var wins, conflicts int
	var wg sync.WaitGroup
	var mu sync.Mutex
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, p.server.URL+p.base+"/bill-payments/batch", strings.NewReader(race))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+p.ownerTok)
			res, err := p.server.Client().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			mu.Lock()
			defer mu.Unlock()
			switch res.StatusCode {
			case http.StatusCreated:
				wins++
			case http.StatusConflict, http.StatusUnprocessableEntity:
				conflicts++
			}
		}()
	}
	wg.Wait()
	if wins != 1 || conflicts != 1 {
		t.Fatalf("batch race wins=%d conflicts=%d", wins, conflicts)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/%d", p.base, billC.ID), "", p.ownerTok, http.StatusOK)
	if paid := decodeJSON[ledger.BillResult](t, data); paid.Status != "paid" || paid.BalanceCents != 0 {
		t.Fatalf("race bill = %+v", paid)
	}
}

// TestWebAssetsCreateRow proves every create field and validation through the
// asset form.
func TestWebAssetsCreateRow(t *testing.T) {
	p := newPagesEnv(t)
	body := `{
		"asset_no": "FA-CREATE", "name": "Press", "description": "Two colour", "serial_number": "SN-9",
		"location": "Bay 2", "asset_account_id": 7004, "accum_depreciation_account_id": 7005,
		"depreciation_expense_account_id": 7006, "acquired_date": "2026-01-01",
		"in_service_date": "2026-02-01", "cost_cents": 240000, "salvage_value_cents": 0,
		"useful_life_months": 24, "auto_depreciate": false, "status": "active",
		"notes": "Installed", "is_active": true
	}`
	_, data := p.do(t, http.MethodPost, p.base+"/assets", body, p.ownerTok, http.StatusCreated)
	asset := decodeJSON[ledger.AssetResult](t, data)
	if asset.Name != "Press" || asset.CostCents != 240000 || asset.UsefulLifeMonths != 24 ||
		asset.SerialNumber != "SN-9" || asset.Location != "Bay 2" {
		t.Fatalf("created = %+v", asset)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/assets/%d", p.base, asset.ID), "", p.ownerTok, http.StatusOK)
	reloaded := decodeJSON[ledger.AssetResult](t, data)
	if reloaded.CostCents != 240000 || reloaded.Description != "Two colour" {
		t.Fatalf("reloaded = %+v", reloaded)
	}
	p.do(t, http.MethodPost, p.base+"/assets", `{
		"name": "", "asset_account_id": 7004, "accum_depreciation_account_id": 7005,
		"depreciation_expense_account_id": 7006, "acquired_date": "2026-01-01",
		"cost_cents": 100, "useful_life_months": 12
	}`, p.ownerTok, http.StatusBadRequest)
	p.do(t, http.MethodPost, p.base+"/assets", `{
		"name": "Bad", "asset_account_id": 7004, "accum_depreciation_account_id": 7005,
		"depreciation_expense_account_id": 7006, "acquired_date": "2026-01-01",
		"cost_cents": 100, "useful_life_months": 12, "status": "nonsense"
	}`, p.ownerTok, http.StatusBadRequest)
}

// TestWebAssetsEditRow proves an edit honours the lease and never rewrites
// accumulated depreciation.
func TestWebAssetsEditRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/assets", `{
		"asset_no": "FA-EDIT", "name": "Desk", "asset_account_id": 7004,
		"accum_depreciation_account_id": 7005, "depreciation_expense_account_id": 7006,
		"acquired_date": "2026-01-01", "in_service_date": "2026-01-01",
		"cost_cents": 12000, "useful_life_months": 12, "auto_depreciate": true, "status": "active"
	}`, p.ownerTok, http.StatusCreated)
	asset := decodeJSON[ledger.AssetResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok, http.StatusOK)
	record := ledgerRecord(t, p.app, ledger.CollectionAssets, asset.ID)
	accumulated := record.GetInt64("accumulated_depreciation_cents")
	if accumulated != 1000 {
		t.Fatalf("accumulated after one month = %d", accumulated)
	}
	editor, _ := p.createStaffMember(p.company, "Asset Editor", "asset-editor@example.test", auth.RoleOwner, nil)
	lock, err := editlock.New(p.policy, nil).Acquire(p.app, editor.Id, p.company.Id, editlock.ResourceAssets, record.Id, false)
	if err != nil {
		t.Fatal(err)
	}
	body := `{
		"asset_no": "FA-EDIT", "name": "Desk (renamed)", "asset_account_id": 7004,
		"accum_depreciation_account_id": 7005, "depreciation_expense_account_id": 7006,
		"acquired_date": "2026-01-01", "in_service_date": "2026-01-01",
		"cost_cents": 12000, "useful_life_months": 12, "auto_depreciate": true, "status": "active"
	}`
	p.do(t, http.MethodPut, fmt.Sprintf("%s/assets/%d", p.base, asset.ID), body, p.ownerTok, http.StatusLocked)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, lock.Token); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodPut, fmt.Sprintf("%s/assets/%d", p.base, asset.ID), body, p.ownerTok, http.StatusOK)
	edited := decodeJSON[ledger.AssetResult](t, data)
	if edited.Name != "Desk (renamed)" {
		t.Fatalf("edited = %+v", edited)
	}
	after := ledgerRecord(t, p.app, ledger.CollectionAssets, asset.ID)
	if after.GetInt64("accumulated_depreciation_cents") != accumulated {
		t.Fatalf("accumulated was rewritten: %d -> %d", accumulated, after.GetInt64("accumulated_depreciation_cents"))
	}
}

// TestWebAssetsShowRow proves the detail, a second idempotent depreciation
// month, the lock date and disposal journals.
func TestWebAssetsShowRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/assets", `{
		"asset_no": "FA-SHOW", "name": "Lift", "asset_account_id": 7004,
		"accum_depreciation_account_id": 7005, "depreciation_expense_account_id": 7006,
		"acquired_date": "2026-01-01", "in_service_date": "2026-01-01",
		"cost_cents": 24000, "useful_life_months": 24, "auto_depreciate": true, "status": "active"
	}`, p.ownerTok, http.StatusCreated)
	asset := decodeJSON[ledger.AssetResult](t, data)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/assets/%d", p.base, asset.ID), "", p.ownerTok, http.StatusOK)
	detail := decodeJSON[ledger.AssetResult](t, data)
	if detail.CostCents != 24000 || detail.CostCents-detail.AccumulatedDepreciationCents != 24000 {
		t.Fatalf("detail = %+v", detail)
	}
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok, http.StatusOK)
	first := decodeJSON[ledger.AssetDepreciationResult](t, data)
	if first.JournalEntryID == 0 {
		t.Fatalf("depreciation = %+v", first)
	}
	// Posting the same period again must not post twice.
	status, replay := p.doAny(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok)
	if status == http.StatusOK {
		var second ledger.AssetDepreciationResult
		_ = json.Unmarshal(replay, &second)
		if second.JournalEntryID != 0 && second.JournalEntryID != first.JournalEntryID {
			t.Fatalf("duplicate depreciation posted: %+v then %+v", first, second)
		}
	}
	// Lock date refuses disposal in a closed period.
	p.company.Set("lock_date", "2026-02-28")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/dispose", p.base, asset.ID), `{
		"disposal_date":"2026-02-15","proceeds_cents":0,"gain_loss_account_id":7003
	}`, p.ownerTok, http.StatusLocked)
	p.company.Set("lock_date", "")
	_ = p.app.Save(p.company)
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/dispose", p.base, asset.ID), `{
		"disposal_date":"2026-02-15","proceeds_cents":25000,"proceeds_account_id":7001,"gain_loss_account_id":7003,"memo":"Sold"
	}`, p.ownerTok, http.StatusOK)
	disposal := decodeJSON[ledger.AssetDisposalResult](t, data)
	if disposal.JournalEntryID == 0 || disposal.GainLossCents <= 0 {
		t.Fatalf("disposal = %+v", disposal)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/assets/%d", p.base, asset.ID), "", p.ownerTok, http.StatusOK)
	disposed := decodeJSON[ledger.AssetResult](t, data)
	if disposed.Status != "disposed" && disposed.Status != "sold" {
		t.Fatalf("asset after disposal = %+v", disposed)
	}
}

func (p *pagesEnv) setLineSourceKind(t *testing.T, linePublicID int64, kind string) {
	t.Helper()
	line := ledgerRecord(t, p.app, ledger.CollectionJournalLines, linePublicID)
	entry, err := p.app.FindRecordById(ledger.CollectionJournalEntries, line.GetString("journal_entry"))
	if err != nil {
		t.Fatal(err)
	}
	entry.Set("source_kind", kind)
	if err := p.app.Save(entry); err != nil {
		t.Fatal(err)
	}
}

func (p *pagesEnv) doAny(t *testing.T, method, path, body, token string) (int, []byte) {
	t.Helper()
	req, _ := http.NewRequest(method, p.server.URL+path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := p.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	return res.StatusCode, buf.Bytes()
}

// TestWebTransfersIndexRow proves the transfer list's search, sort, 25-row
// pagination and section isolation.
func TestWebTransfersIndexRow(t *testing.T) {
	p := newPagesEnv(t)
	for i := 0; i < 28; i++ {
		p.do(t, http.MethodPost, p.base+"/transfers", fmt.Sprintf(`{
			"transfer_no": "TR-%03d", "transfer_date": "2026-05-%02d",
			"from_account_id": 7001, "to_account_id": 7010,
			"from_amount_cents": %d, "to_amount_cents": %d, "memo": "Move"
		}`, i, i%28+1, 100+i, 100+i), p.ownerTok, http.StatusCreated)
	}
	var page struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	_, data := p.do(t, http.MethodGet, p.base+"/transfers", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Total int `json:"total"`
		} `json:"meta"`
	}](t, data)
	if len(page.Items) != 25 || page.Meta.Total != 28 {
		t.Fatalf("transfers page = %d/%d", len(page.Items), page.Meta.Total)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/transfers?q=TR-027", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Total int `json:"total"`
		} `json:"meta"`
	}](t, data)
	if page.Meta.Total != 1 || page.Items[0]["transfer_no"] != "TR-027" {
		t.Fatalf("transfer search = %+v", page)
	}
	_, customerToken := p.createStaffMember(p.company, "Transfer Customer", "transfer-customer@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	p.do(t, http.MethodGet, p.base+"/transfers", "", customerToken, http.StatusForbidden)
}

// TestWebTransfersCreateRow proves a transfer moves both legs, stores cross
// currency amounts, and refuses same-account, unequal and locked drafts.
func TestWebTransfersCreateRow(t *testing.T) {
	p := newPagesEnv(t)
	usd := p.insertAccount(p.company, 7012, "1020", "USD Savings", "asset", "bank", "debit", "USD")
	p.saveRecord("company_currencies", map[string]any{
		"company": p.company.Id, "currency_code": "USD", "is_home": false, "is_active": true,
	})
	p.saveRecord("exchange_rates", map[string]any{
		"company": p.company.Id, "base_code": "USD", "quote_code": "CAD",
		"rate": "1.35000000", "rate_date": "2026-05-01", "source": "manual",
	})
	_, data := p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_no": "TR-100", "transfer_date": "2026-05-02",
		"from_account_id": 7001, "to_account_id": 7010,
		"from_amount_cents": 12345, "to_amount_cents": 12345, "memo": "Reserve"
	}`, p.ownerTok, http.StatusCreated)
	transfer := decodeJSON[ledger.TransferResult](t, data)
	if transfer.Status != "draft" || transfer.FromAmountCents != 12345 || transfer.ToAmountCents != 12345 {
		t.Fatalf("draft = %+v", transfer)
	}
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/transfers/%d/actions/post", p.base, transfer.ID), "", p.ownerTok, http.StatusOK)
	posted := decodeJSON[ledger.TransferResult](t, data)
	if posted.Status != "posted" || posted.JournalEntryID == 0 {
		t.Fatalf("posted = %+v", posted)
	}
	var debit, credit ledger.Cents
	transferEntry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, posted.JournalEntryID)
	lines, _ := p.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "public_id", 10, 0,
		dbx.Params{"entry": transferEntry.Id})
	for _, line := range lines {
		debit += ledger.Cents(line.GetInt64("debit_cents"))
		credit += ledger.Cents(line.GetInt64("credit_cents"))
	}
	if debit != 12345 || credit != 12345 {
		t.Fatalf("transfer journal debit=%d credit=%d", debit, credit)
	}
	// Cross-currency: 100 USD out becomes 135 CAD in.
	_, data = p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_no": "TR-USD", "transfer_date": "2026-05-03",
		"from_account_id": 7001, "to_account_id": 7012,
		"from_amount_cents": 13500, "to_amount_cents": 10000, "memo": "FX"
	}`, p.ownerTok, http.StatusCreated)
	fx := decodeJSON[ledger.TransferResult](t, data)
	if fx.FromAmountCents != 13500 || fx.ToAmountCents != 10000 {
		t.Fatalf("fx transfer = %+v", fx)
	}
	p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_date": "2026-05-04", "from_account_id": 7001, "to_account_id": 7001,
		"from_amount_cents": 100, "to_amount_cents": 100
	}`, p.ownerTok, http.StatusBadRequest)
	p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_date": "2026-05-04", "from_account_id": 7001, "to_account_id": 7010,
		"from_amount_cents": 100, "to_amount_cents": 90
	}`, p.ownerTok, http.StatusBadRequest)
	p.company.Set("lock_date", "2026-05-31")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_date": "2026-05-20", "from_account_id": 7001, "to_account_id": 7010,
		"from_amount_cents": 100, "to_amount_cents": 100
	}`, p.ownerTok, http.StatusCreated)
	locked := decodeJSON[ledger.TransferResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/transfers/%d/actions/post", p.base, locked.ID), "", p.ownerTok, http.StatusLocked)
	p.company.Set("lock_date", "")
	_ = p.app.Save(p.company)
	_ = usd
}

// TestWebTransfersEditRow proves a draft edit takes the lease and a posted
// transfer cannot be edited.
func TestWebTransfersEditRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_no": "TR-EDIT", "transfer_date": "2026-05-02",
		"from_account_id": 7001, "to_account_id": 7010,
		"from_amount_cents": 1000, "to_amount_cents": 1000
	}`, p.ownerTok, http.StatusCreated)
	transfer := decodeJSON[ledger.TransferResult](t, data)
	record := ledgerRecord(t, p.app, ledger.CollectionTransfers, transfer.ID)
	editor, _ := p.createStaffMember(p.company, "Transfer Editor", "transfer-editor@example.test", auth.RoleOwner, nil)
	lock, err := editlock.New(p.policy, nil).Acquire(p.app, editor.Id, p.company.Id, editlock.ResourceTransfers, record.Id, false)
	if err != nil {
		t.Fatal(err)
	}
	update := `{"transfer_no":"TR-EDIT","transfer_date":"2026-05-02","from_account_id":7001,"to_account_id":7010,"from_amount_cents":2000,"to_amount_cents":2000}`
	p.do(t, http.MethodPut, fmt.Sprintf("%s/transfers/%d", p.base, transfer.ID), update, p.ownerTok, http.StatusLocked)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, lock.Token); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodPut, fmt.Sprintf("%s/transfers/%d", p.base, transfer.ID), update, p.ownerTok, http.StatusOK)
	edited := decodeJSON[ledger.TransferResult](t, data)
	if edited.FromAmountCents != 2000 {
		t.Fatalf("edited = %+v", edited)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/transfers/%d/actions/post", p.base, transfer.ID), "", p.ownerTok, http.StatusOK)
	p.do(t, http.MethodPut, fmt.Sprintf("%s/transfers/%d", p.base, transfer.ID), update, p.ownerTok, http.StatusConflict)
}

// TestWebTransfersShowRow proves the transfer detail shape and cross-company
// isolation.
func TestWebTransfersShowRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_no": "TR-SHOW", "transfer_date": "2026-05-02",
		"from_account_id": 7001, "to_account_id": 7010,
		"from_amount_cents": 999, "to_amount_cents": 999, "memo": "Show"
	}`, p.ownerTok, http.StatusCreated)
	transfer := decodeJSON[ledger.TransferResult](t, data)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/transfers/%d", p.base, transfer.ID), "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"transfer_no":"TR-SHOW"`) || !strings.Contains(string(data), `"from_amount_cents":999`) {
		t.Fatalf("detail = %s", data)
	}
	other := p.saveRecord("companies", map[string]any{
		"name": "Other", "slug": "other", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	_, otherToken := p.createStaffMember(other, "Other Owner", "transfer-other@example.test", auth.RoleOwner, nil)
	p.do(t, http.MethodGet, fmt.Sprintf("/api/lineledger/companies/other/transfers/%d", transfer.ID), "", otherToken, http.StatusNotFound)
}

// TestWebBankingRegisterRow proves the register's running balance, source
// filter and from/to range over HTTP.
func TestWebBankingRegisterRow(t *testing.T) {
	p := newPagesEnv(t)
	first, lines := p.postEntry(t, "2026-05-01", 7001, 7008, 10000, "Sale")
	second, _ := p.postEntry(t, "2026-05-05", 7003, 7001, 2500, "Supplies")
	third, _ := p.postEntry(t, "2026-05-10", 7001, 7008, 5000, "Sale 2")
	if _, err := p.app.DB().NewQuery(`
		UPDATE journal_lines SET cleared_at = '2026-05-02' WHERE company = {:company} AND public_id = {:line}
	`).Bind(dbx.Params{"company": p.company.Id, "line": lines[7001]}).Execute(); err != nil {
		t.Fatal(err)
	}

	_, data := p.do(t, http.MethodGet, p.base+"/accounts/7001/register", "", p.ownerTok, http.StatusOK)
	register := decodeJSON[ledger.AccountRegisterResult](t, data)
	if register.AccountID != 7001 || register.ClosingBalanceCents != 12500 || len(register.Entries) != 3 {
		t.Fatalf("register = %+v", register)
	}
	if register.Entries[0].RunningBalanceCents != 10000 || register.Entries[2].RunningBalanceCents != 12500 {
		t.Fatalf("running balances = %+v", register.Entries)
	}
	if !register.Entries[0].Cleared || register.Entries[1].Cleared || register.Entries[2].Cleared {
		t.Fatalf("cleared markers = %+v", register.Entries)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/accounts/7001/register?from=2026-05-02&to=2026-05-09", "", p.ownerTok, http.StatusOK)
	rangeRegister := decodeJSON[ledger.AccountRegisterResult](t, data)
	if rangeRegister.OpeningBalanceCents != 10000 || rangeRegister.ClosingBalanceCents != 7500 ||
		rangeRegister.LedgerBalanceCents != 12500 || rangeRegister.ClearedBalanceCents != 10000 {
		t.Fatalf("range register = %s", data)
	}
	// A credit account counts up, and a draft is in neither balance.
	for _, query := range []string{
		"UPDATE journal_lines SET cleared_at = '2026-05-02' WHERE company = {:company} AND public_id = {:line}",
		"UPDATE journal_entries SET is_posted = false WHERE company = {:company} AND public_id = {:entry}",
	} {
		if _, err := p.app.DB().NewQuery(query).Bind(dbx.Params{"company": p.company.Id, "line": lines[7008], "entry": third}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	_, data = p.do(t, http.MethodGet, p.base+"/accounts/7008/register", "", p.ownerTok, http.StatusOK)
	if credit := decodeJSON[ledger.AccountRegisterResult](t, data); credit.LedgerBalanceCents != 10000 || credit.ClearedBalanceCents != 10000 {
		t.Fatalf("credit register = %s", data)
	}
	p.do(t, http.MethodGet, p.base+"/accounts/9999/register", "", p.ownerTok, http.StatusNotFound)
	_, customerToken := p.createStaffMember(p.company, "Register Customer", "register-customer@example.test", auth.RoleCustom, []string{string(auth.SectionCustomers)})
	p.do(t, http.MethodGet, p.base+"/accounts/7001/register", "", customerToken, http.StatusForbidden)

	// Every debit of an entry counts, not only its largest.
	if _, err := p.app.DB().NewQuery("UPDATE journal_lines SET debit_cents = 100, credit_cents = 0 WHERE company = {:company} AND public_id = {:line}").
		Bind(dbx.Params{"company": p.company.Id, "line": lines[7008]}).Execute(); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/journal-entries?status=posted", "", p.ownerTok, http.StatusOK)
	list := decodeJSON[struct {
		Items []struct {
			ID    int64        `json:"id"`
			Total ledger.Cents `json:"total_debit_cents"`
		} `json:"items"`
	}](t, data)
	totals := map[int64]ledger.Cents{}
	for _, entry := range list.Items {
		totals[entry.ID] = entry.Total
	}
	if totals[first] != 10100 || totals[second] != 2500 {
		t.Fatalf("journal totals = %+v", totals)
	}
	_, bankingToken := p.createStaffMember(p.company, "Banking staff", "register-banking@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	p.do(t, http.MethodGet, p.base+"/journal-entries", "", bankingToken, http.StatusForbidden)
}

type reviewLineSeed struct {
	date        string
	amount      int64
	description string
	status      string
}

func (p *pagesEnv) addReviewImport(t *testing.T, accountPublicID int64, status string, seeds ...reviewLineSeed) (*core.Record, []*core.Record) {
	t.Helper()
	account, err := p.app.FindFirstRecordByFilter(ledger.CollectionAccounts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": p.company.Id, "id": accountPublicID})
	if err != nil {
		account = p.insertAccount(p.company, accountPublicID, fmt.Sprintf("%d", accountPublicID), fmt.Sprintf("Bank %d", accountPublicID), "asset", "bank", "debit", "")
	}
	p.reviewImportSeq++
	imp := p.saveRecord("bank_statement_imports", map[string]any{
		"public_id": 18000 + p.reviewImportSeq, "company": p.company.Id, "account": account.Id,
		"source_format": "csv", "status": status, "line_count": len(seeds),
		"statement_begin_balance_cents": 0, "statement_end_balance_cents": 0,
	})
	lines := make([]*core.Record, 0, len(seeds))
	for i, seed := range seeds {
		statusValue := seed.status
		if statusValue == "" {
			statusValue = "unmatched"
		}
		p.reviewImportSeq++
		lines = append(lines, p.saveRecord("bank_statement_lines", map[string]any{
			"public_id": 19000 + p.reviewImportSeq, "company": p.company.Id,
			"bank_statement_import": imp.Id, "account": account.Id, "line_order": i,
			"txn_date": seed.date, "amount_cents": seed.amount, "description": seed.description,
			"fingerprint":  fmt.Sprintf("%s-%d-%d", seed.description, accountPublicID, i),
			"match_status": statusValue,
		}))
	}
	return imp, lines
}

func (p *pagesEnv) acquireLease(t *testing.T, user *core.Record, resource, recordID string) (string, map[string]string) {
	t.Helper()
	lock, err := editlock.New(p.policy, nil).Acquire(p.app, user.Id, p.company.Id, resource, recordID, false)
	if err != nil {
		t.Fatal(err)
	}
	return lock.Token, map[string]string{"X-Edit-Lock-Token": lock.Token, "X-Edit-Lock-Version": lock.Version}
}

// TestWebBankingReviewRow proves the review queue's rules badge, exclude and
// bulk actions, tax-coded split, pay-bills suggestion, leases and isolation.
func TestWebBankingReviewRow(t *testing.T) {
	p := newPagesEnv(t)
	imp, lines := p.addReviewImport(t, 8011, "committed",
		reviewLineSeed{date: "2026-05-01", amount: -1050, description: "Paper Store"},
		reviewLineSeed{date: "2026-05-02", amount: 5000, description: "Customer deposit"},
	)
	_, bulkLines := p.addReviewImport(t, 8012, "committed",
		reviewLineSeed{date: "2026-05-03", amount: -700, description: "Bulk A"},
		reviewLineSeed{date: "2026-05-04", amount: -800, description: "Bulk B"},
	)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7350, "company": p.company.Id, "name": "State Revenue",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	taxCode := p.saveRecord("tax_codes", map[string]any{
		"public_id": 7300, "company": p.company.Id, "name": "GST 5%", "code": "GST5",
		"rate": "5", "applies_to": "both", "is_recoverable": true, "is_active": true,
		"tax_agency": agency.Id,
	})
	p.do(t, http.MethodPost, p.base+"/bank-rules", `{
		"name": "Paper rule", "match_type": "contains", "match_pattern": "Paper",
		"action_account_id": 7003, "priority": 1, "is_active": true
	}`, p.ownerTok, http.StatusCreated)
	_, data := p.do(t, http.MethodGet, p.base+"/bank-statement-review", "", p.ownerTok, http.StatusOK)
	var review struct {
		Items []struct {
			ID              int64  `json:"id"`
			Description     string `json:"description"`
			AmountCents     int64  `json:"amount_cents"`
			CoveredRuleName string `json:"covered_rule_name"`
			SuggestedBillID *int64 `json:"suggested_bill_id"`
			AccountCode     string `json:"account_code"`
			ImportStatus    string `json:"import_status"`
		} `json:"items"`
	}
	review = decodeJSON[struct {
		Items []struct {
			ID              int64  `json:"id"`
			Description     string `json:"description"`
			AmountCents     int64  `json:"amount_cents"`
			CoveredRuleName string `json:"covered_rule_name"`
			SuggestedBillID *int64 `json:"suggested_bill_id"`
			AccountCode     string `json:"account_code"`
			ImportStatus    string `json:"import_status"`
		} `json:"items"`
	}](t, data)
	if len(review.Items) != 4 {
		t.Fatalf("review queue = %+v", review.Items)
	}
	var paper map[string]any
	for _, item := range review.Items {
		if item.Description == "Paper Store" {
			paper = map[string]any{"covered": item.CoveredRuleName, "code": item.AccountCode, "status": item.ImportStatus}
		}
	}
	if paper["covered"] != "Paper rule" || paper["code"] != "8011" || paper["status"] != "committed" {
		t.Fatalf("rule badge = %+v", paper)
	}
	// While another member holds the import lease, review writes answer 423.
	editor, _ := p.createStaffMember(p.company, "Review Editor", "review-editor@example.test", auth.RoleOwner, nil)
	token, headers := p.acquireLease(t, editor, editlock.ResourceBankStatementImports, imp.Id)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/actions/exclude", p.base, lines[0].GetInt64("public_id")), `{"excluded":true}`, p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/actions/exclude", p.base, lines[0].GetInt64("public_id")), `{"excluded":true}`, p.ownerTok, headers, http.StatusOK)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, token); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bank-statement-review?show_excluded=1", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), "Paper Store") {
		t.Fatalf("excluded row = %s", data)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/actions/exclude", p.base, lines[0].GetInt64("public_id")), `{"excluded":false}`, p.ownerTok, http.StatusOK)
	// Bulk exclude, include, then bulk categorize the two 8012 lines.
	bulkIDs := []int64{bulkLines[0].GetInt64("public_id"), bulkLines[1].GetInt64("public_id")}
	bulkBody := func(excluded bool) string {
		return fmt.Sprintf(`{"line_ids":[%d,%d],"excluded":%t}`, bulkIDs[0], bulkIDs[1], excluded)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/bank-statement-lines/actions/bulk-excluded", bulkBody(true), p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"count":2`) {
		t.Fatalf("bulk exclude = %s", data)
	}
	p.do(t, http.MethodPost, p.base+"/bank-statement-lines/actions/bulk-excluded", bulkBody(false), p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodPost, p.base+"/bank-statement-lines/actions/bulk-categorize", fmt.Sprintf(`{
		"line_ids":[%d,%d],"account_id":7003,"contact_id":%d
	}`, bulkIDs[0], bulkIDs[1], p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"count":2`) {
		t.Fatalf("bulk categorize = %s", data)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bank-statement-review", "", p.ownerTok, http.StatusOK)
	if strings.Contains(string(data), "Bulk A") || strings.Contains(string(data), "Bulk B") {
		t.Fatalf("bulk lines still in review: %s", data)
	}
	// Lines accepted elsewhere are skipped, as in Laravel, not posted or refused.
	for _, path := range []string{"bulk-categorize", "bulk-excluded"} {
		body := bulkBody(true)
		if path == "bulk-categorize" {
			body = fmt.Sprintf(`{"line_ids":[%d,%d],"account_id":7003}`, bulkIDs[0], bulkIDs[1])
		}
		_, data = p.do(t, http.MethodPost, p.base+"/bank-statement-lines/actions/"+path, body, p.ownerTok, http.StatusOK)
		if !strings.Contains(string(data), `"count":0`) {
			t.Fatalf("%s on accepted lines = %s", path, data)
		}
	}
	// Split the tax-coded outflow: 10.50 gross at 5% is 10.00 expense + 0.50 tax.
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/split", p.base, lines[0].GetInt64("public_id")), fmt.Sprintf(`{
		"contact_id": %d, "splits": [{"account_id":7003,"amount_cents":1050,"tax_code_id":%d}]
	}`, p.vendorA.GetInt64("public_id"), taxCode.GetInt64("public_id")), p.ownerTok, http.StatusOK)
	split := decodeJSON[ledger.BankStatementSplitResult](t, data)
	if split.JournalEntryID == 0 || split.ExpenseID == nil || split.Line.MatchStatus != "created" || split.AmountCents != 1050 {
		t.Fatalf("split = %+v", split)
	}
	splitEntry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, split.JournalEntryID)
	splitLines, _ := p.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "public_id", 20, 0,
		dbx.Params{"entry": splitEntry.Id})
	var taxLine ledger.Cents
	for _, line := range splitLines {
		if line.GetString("tax_agency") != "" || line.GetInt64("debit_cents") == 50 {
			taxLine += ledger.Cents(line.GetInt64("debit_cents"))
		}
	}
	if taxLine != 50 {
		t.Fatalf("split tax lines = %+v", splitLines)
	}
	// Split totals must match the statement line exactly.
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/split", p.base, lines[1].GetInt64("public_id")), `{
		"splits":[{"account_id":7008,"amount_cents":4999},{"account_id":7008,"amount_cents":2}]
	}`, p.ownerTok, http.StatusUnprocessableEntity)
	// Split the inflow across two income accounts.
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/split", p.base, lines[1].GetInt64("public_id")), `{
		"splits":[{"account_id":7008,"amount_cents":3000},{"account_id":7008,"amount_cents":2000}]
	}`, p.ownerTok, http.StatusOK)
	inflow := decodeJSON[ledger.BankStatementSplitResult](t, data)
	if inflow.DepositID == nil || inflow.AmountCents != 5000 {
		t.Fatalf("inflow split = %+v", inflow)
	}
	// Pay-bills picker: two open bills for one supplier, allocation stored and
	// then recorded through the normal review accept path.
	bill1 := p.createBill(t, p.vendorA.GetInt64("public_id"), "PICK-1", "2026-05-01", 600, true)
	bill2 := p.createBill(t, p.vendorA.GetInt64("public_id"), "PICK-2", "2026-05-01", 900, true)
	_, payLines := p.addReviewImport(t, 8013, "committed", reviewLineSeed{date: "2026-05-05", amount: -1500, description: "Pay vendor"})
	payLineID := payLines[0].GetInt64("public_id")
	// The payee comes from the contact suggestion, as the picker does.
	p.do(t, http.MethodPut, fmt.Sprintf("%s/bank-statement-lines/%d/bill-suggestion", p.base, payLineID), fmt.Sprintf(`{
		"bill_allocations":[{"bill_id":%d,"amount_cents":600},{"bill_id":%d,"amount_cents":900}]
	}`, bill1.ID, bill2.ID), p.ownerTok, http.StatusOK)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/record", p.base, payLineID), fmt.Sprintf(`{
		"contact_id": %d, "bill_allocations":[{"bill_id":%d,"amount_cents":600},{"bill_id":%d,"amount_cents":900}]
	}`, p.vendorA.GetInt64("public_id"), bill1.ID, bill2.ID), p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/bills/%d", p.base, bill1.ID), "", p.ownerTok, http.StatusOK)
	if paid := decodeJSON[ledger.BillResult](t, data); paid.Status != "paid" {
		t.Fatalf("bill 1 after pay-bills = %+v", paid)
	}
	// Staged imports are never listed.
	_, staged := p.addReviewImport(t, 8014, "parsed", reviewLineSeed{date: "2026-05-06", amount: -100, description: "Staged only"})
	_, data = p.do(t, http.MethodGet, p.base+"/bank-statement-review", "", p.ownerTok, http.StatusOK)
	if strings.Contains(string(data), "Staged only") {
		t.Fatalf("staged line leaked into review: %s", data)
	}
	_ = staged
	// Another company sees none of these ids.
	other := p.saveRecord("companies", map[string]any{
		"name": "Other", "slug": "other", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	_, otherToken := p.createStaffMember(other, "Other Review", "review-other@example.test", auth.RoleOwner, nil)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/actions/exclude", p.base, lines[1].GetInt64("public_id")), `{"excluded":true}`, otherToken, http.StatusNotFound)
}

// TestWebTaxReturnsIndexRow proves the return list filters, sort, 25-row
// pagination and Reports section gate.
func TestWebTaxReturnsIndexRow(t *testing.T) {
	p := newPagesEnv(t)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7400, "company": p.company.Id, "name": "State Revenue",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	for i := 0; i < 28; i++ {
		p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
			"tax_agency_id": %d, "tax_return_no": "TR-IDX-%03d",
			"period_start": "2025-%02d-01", "period_end": "2025-%02d-28"
		}`, agency.GetInt64("public_id"), i, i%12+1, i%12+1), p.ownerTok, http.StatusCreated)
	}
	var page struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Total int `json:"total"`
		} `json:"meta"`
	}
	_, data := p.do(t, http.MethodGet, p.base+"/tax-returns", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Total int `json:"total"`
		} `json:"meta"`
	}](t, data)
	if len(page.Items) != 25 || page.Meta.Total != 28 {
		t.Fatalf("tax returns page = %d/%d", len(page.Items), page.Meta.Total)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/tax-returns?q=TR-IDX-027", "", p.ownerTok, http.StatusOK)
	page = decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Meta  struct {
			Total int `json:"total"`
		} `json:"meta"`
	}](t, data)
	if page.Meta.Total != 1 || page.Items[0]["tax_return_no"] != "TR-IDX-027" {
		t.Fatalf("tax return search = %+v", page)
	}
	// Returns are gated by Reports, matching Laravel Section::forRouteName.
	_, accountingToken := p.createStaffMember(p.company, "Accounting Clerk", "tax-accounting@example.test", auth.RoleCustom, []string{string(auth.SectionAccounting)})
	p.do(t, http.MethodGet, p.base+"/tax-returns", "", accountingToken, http.StatusForbidden)
	_, reportsToken := p.createStaffMember(p.company, "Reports Clerk", "tax-reports@example.test", auth.RoleCustom, []string{string(auth.SectionReports)})
	p.do(t, http.MethodGet, p.base+"/tax-returns", "", reportsToken, http.StatusOK)
	p.do(t, http.MethodGet, p.base+"/tax-agencies", "", reportsToken, http.StatusOK)
	p.do(t, http.MethodGet, p.base+"/tax-codes", "", reportsToken, http.StatusOK)
	p.do(t, http.MethodPost, p.base+"/tax-agencies", `{"name":"No","liability_account_id":7007}`, reportsToken, http.StatusForbidden)
}

// TestWebTaxReturnsCreateRow proves number, reference, exclusions and
// adjustments save in one create, excluded lines stay listed on reload, and the
// adjustment accounts are filtered and labelled like Laravel.
func TestWebTaxReturnsCreateRow(t *testing.T) {
	p := newPagesEnv(t)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7401, "company": p.company.Id, "name": "State Revenue",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	_, lineIDs := p.postEntry(t, "2026-04-15", 7001, 7007, 10000, "Collected")
	collectedLineID := lineIDs[7007]
	p.setLineSourceKind(t, collectedLineID, "invoice")
	_, paidIDs := p.postEntry(t, "2026-04-20", 7007, 7001, 2000, "Input tax")
	p.setLineSourceKind(t, paidIDs[7007], "bill")
	_, data := p.do(t, http.MethodGet, p.base+"/tax-returns/options?tax_agency_id="+fmt.Sprintf("%d", agency.GetInt64("public_id")), "", p.ownerTok, http.StatusOK)
	var options struct {
		Adjustments []struct {
			ID            int64  `json:"id"`
			Name          string `json:"name"`
			NoLedgerEntry bool   `json:"no_ledger_entry"`
		} `json:"adjustment_accounts"`
		NextReturnNo string `json:"next_return_no"`
	}
	options = decodeJSON[struct {
		Adjustments []struct {
			ID            int64  `json:"id"`
			Name          string `json:"name"`
			NoLedgerEntry bool   `json:"no_ledger_entry"`
		} `json:"adjustment_accounts"`
		NextReturnNo string `json:"next_return_no"`
	}](t, data)
	if len(options.Adjustments) == 0 || options.Adjustments[0].ID != 7007 || !strings.Contains(options.Adjustments[0].Name, "no ledger entry") || options.NextReturnNo == "" {
		t.Fatalf("adjustment options = %+v", options)
	}
	for _, account := range options.Adjustments[1:] {
		if account.ID == 7007 {
			t.Fatalf("payable account repeated in options: %+v", options.Adjustments)
		}
	}
	_, data = p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "tax_return_no": "TR-CUSTOM-1", "period_start": "2026-04-01",
		"period_end": "2026-04-30", "filing_reference": "REF-9", "notes": "April",
		"excluded_journal_line_ids": [%d],
		"adjustments": [{"kind":"other","account_id":7003,"amount_cents":500,"memo":"Round"}]
	}`, agency.GetInt64("public_id"), collectedLineID), p.ownerTok, http.StatusCreated)
	created := decodeJSON[ledger.TaxFiling](t, data)
	if created.TaxReturnNo != "TR-CUSTOM-1" || created.Status != "draft" || created.FilingReference == nil || *created.FilingReference != "REF-9" {
		t.Fatalf("created = %+v", created)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), "", p.ownerTok, http.StatusOK)
	var detail struct {
		Return ledger.TaxFiling `json:"return"`
	}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	if detail.Return.TaxReturnNo != "TR-CUSTOM-1" || detail.Return.Collected != 0 {
		t.Fatalf("reloaded return = %+v", detail.Return)
	}
	if detail.Return.Lines == nil || len(*detail.Return.Lines) == 0 {
		t.Fatalf("draft has no lines: %+v", detail.Return)
	}
	foundExcluded := false
	for _, line := range *detail.Return.Lines {
		if line.ID == collectedLineID {
			foundExcluded = line.Excluded
		}
	}
	if !foundExcluded {
		t.Fatalf("excluded line not listed/flagged: %+v", *detail.Return.Lines)
	}
	if detail.Return.Adjustments == nil || len(*detail.Return.Adjustments) != 1 || (*detail.Return.Adjustments)[0].AmountCents != 500 {
		t.Fatalf("adjustments = %+v", detail.Return.Adjustments)
	}
	// A duplicate return number is refused.
	p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "tax_return_no": "TR-CUSTOM-1", "period_start": "2026-05-01",
		"period_end": "2026-05-31"
	}`, agency.GetInt64("public_id")), p.ownerTok, http.StatusBadRequest)
}

// TestWebTaxReturnsEditRow proves the return lease, an edited draft keeps its
// exclusions, and a filed return refuses further edits.
func TestWebTaxReturnsEditRow(t *testing.T) {
	p := newPagesEnv(t)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7402, "company": p.company.Id, "name": "State Revenue",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	_, data := p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "period_start": "2026-04-01", "period_end": "2026-04-30"
	}`, agency.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	created := decodeJSON[ledger.TaxFiling](t, data)
	record := ledgerRecord(t, p.app, ledger.CollectionTaxReturns, created.ID)
	editor, _ := p.createStaffMember(p.company, "Tax Editor", "tax-editor@example.test", auth.RoleOwner, nil)
	token, headers := p.acquireLease(t, editor, editlock.ResourceTaxReturns, record.Id)
	body := fmt.Sprintf(`{"tax_agency_id":%d,"period_start":"2026-04-01","period_end":"2026-04-30","notes":"Locked"}`, agency.GetInt64("public_id"))
	p.do(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), body, p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), body, p.ownerTok, headers, http.StatusOK)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, token); err != nil {
		t.Fatal(err)
	}
	// File it, then an edit is a conflict.
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/post", p.base, created.ID), `{"accepted_difference_cents":0}`, p.ownerTok, http.StatusOK)
	p.do(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), body, p.ownerTok, http.StatusConflict)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/post", p.base, created.ID), `{"accepted_difference_cents":0}`, p.ownerTok, http.StatusConflict)
}

// TestWebTaxReturnsShowRow proves the filed detail, void with reason and the
// draft/filed/void state rules.
func TestWebTaxReturnsShowRow(t *testing.T) {
	p := newPagesEnv(t)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7403, "company": p.company.Id, "name": "State Revenue",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	_, data := p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "tax_return_no": "TR-SHOW-1", "period_start": "2026-04-01",
		"period_end": "2026-04-30"
	}`, agency.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	created := decodeJSON[ledger.TaxFiling](t, data)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), "", p.ownerTok, http.StatusOK)
	var draft struct {
		Return ledger.TaxFiling `json:"return"`
	}
	_ = json.Unmarshal(data, &draft)
	if draft.Return.Status != "draft" {
		t.Fatalf("draft detail = %+v", draft.Return)
	}
	// Two concurrent files of one return: exactly one wins.
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			req, _ := http.NewRequest(http.MethodPost, p.server.URL+fmt.Sprintf("%s/tax-returns/%d/actions/post", p.base, created.ID), strings.NewReader(`{"accepted_difference_cents":0}`))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+p.ownerTok)
			res, err := p.server.Client().Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			defer res.Body.Close()
			mu.Lock()
			defer mu.Unlock()
			switch res.StatusCode {
			case http.StatusOK:
				wins++
			case http.StatusConflict, http.StatusBadRequest, http.StatusLocked:
				conflicts++
			}
		}()
	}
	wg.Wait()
	if wins != 1 || conflicts != 1 {
		t.Fatalf("file race wins=%d conflicts=%d", wins, conflicts)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), "", p.ownerTok, http.StatusOK)
	var filed struct {
		Return ledger.TaxFiling `json:"return"`
	}
	_ = json.Unmarshal(data, &filed)
	if filed.Return.Status != "filed" || filed.Return.FiledAt == nil {
		t.Fatalf("filed detail = %+v", filed.Return)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/void", p.base, created.ID), `{"reason":"Wrong period"}`, p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), "", p.ownerTok, http.StatusOK)
	var voided struct {
		Return ledger.TaxFiling `json:"return"`
	}
	_ = json.Unmarshal(data, &voided)
	if voided.Return.Status != "void" || voided.Return.VoidReason == nil || *voided.Return.VoidReason != "Wrong period" {
		t.Fatalf("void detail = %+v", voided.Return)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/post", p.base, created.ID), `{"accepted_difference_cents":0}`, p.ownerTok, http.StatusConflict)
}

func (p *pagesEnv) filedTaxReturn(t *testing.T, number string) ledger.TaxFiling {
	t.Helper()
	p.taxAgencySeq++
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7450 + p.taxAgencySeq, "company": p.company.Id, "name": "State Revenue " + number,
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	_, data := p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "tax_return_no": %q, "period_start": "2026-04-01",
		"period_end": "2026-04-30"
	}`, agency.GetInt64("public_id"), number), p.ownerTok, http.StatusCreated)
	created := decodeJSON[ledger.TaxFiling](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/post", p.base, created.ID), `{"accepted_difference_cents":0}`, p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d", p.base, created.ID), "", p.ownerTok, http.StatusOK)
	var detail struct {
		Return ledger.TaxFiling `json:"return"`
	}
	if err := json.Unmarshal(data, &detail); err != nil {
		t.Fatal(err)
	}
	return detail.Return
}

// TestWebTaxReturnsPaymentsCreateRow proves every payment field posts the exact
// journal and that a missing component account is refused with its message.
func TestWebTaxReturnsPaymentsCreateRow(t *testing.T) {
	p := newPagesEnv(t)
	returned := p.filedTaxReturn(t, "TR-PAY-1")
	method := p.saveRecord("payment_methods", map[string]any{
		"public_id": 7500, "company": p.company.Id, "name": "EFT", "is_cheque": false, "is_active": true,
	})
	_, data := p.do(t, http.MethodGet, p.base+"/tax-returns/options", "", p.ownerTok, http.StatusOK)
	var options struct {
		BankAccounts []map[string]any `json:"bank_accounts"`
		Methods      []map[string]any `json:"payment_methods"`
		NextPayment  string           `json:"next_payment_no"`
		Today        string           `json:"today"`
	}
	options = decodeJSON[struct {
		BankAccounts []map[string]any `json:"bank_accounts"`
		Methods      []map[string]any `json:"payment_methods"`
		NextPayment  string           `json:"next_payment_no"`
		Today        string           `json:"today"`
	}](t, data)
	if len(options.BankAccounts) != 2 || len(options.Methods) != 1 || options.NextPayment == "" ||
		options.Today != string(ledger.CompanyToday(p.company)) {
		t.Fatalf("payment options = %+v", options)
	}
	body := fmt.Sprintf(`{
		"payment_no": "TRP-CUSTOM-1", "payment_date": "2026-05-15", "direction": "outgoing",
		"bank_account_id": 7001, "payment_method_id": %d, "reference": "WIRE-9", "notes": "Paid",
		"net_amount_cents": 500, "interest_cents": 50, "interest_account_id": 7003,
		"penalty_cents": 100, "penalty_account_id": 7003,
		"commission_cents": 25, "commission_account_id": 7003
	}`, method.GetInt64("public_id"))
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), body, p.ownerTok, http.StatusCreated)
	payment := decodeJSON[ledger.TaxPayment](t, data)
	if payment.PaymentNo != "TRP-CUSTOM-1" || payment.Total != 675 || payment.Reference == nil || *payment.Reference != "WIRE-9" ||
		payment.PaymentMethodID == nil || *payment.PaymentMethodID != method.GetInt64("public_id") ||
		payment.InterestAccount == nil || payment.PenaltyAccount == nil || payment.CommissionAccount == nil {
		t.Fatalf("payment = %+v", payment)
	}
	entry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, *payment.JournalEntryID)
	var debit, credit ledger.Cents
	lines, _ := p.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "public_id", 20, 0, dbx.Params{"entry": entry.Id})
	for _, line := range lines {
		debit += ledger.Cents(line.GetInt64("debit_cents"))
		credit += ledger.Cents(line.GetInt64("credit_cents"))
	}
	if debit != 675 || credit != 675 {
		t.Fatalf("payment journal debit=%d credit=%d lines=%d", debit, credit, len(lines))
	}
	// Every amount that names an account must name a real one.
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), `{
		"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,
		"net_amount_cents":500,"penalty_cents":100
	}`, p.ownerTok, http.StatusBadRequest)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), `{
		"payment_date":"2026-05-15","direction":"sideways","bank_account_id":7001,
		"net_amount_cents":500
	}`, p.ownerTok, http.StatusBadRequest)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), `{
		"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,
		"net_amount_cents":0
	}`, p.ownerTok, http.StatusBadRequest)
	// An unfiled return cannot take a payment.
	unfiledAgency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7499, "company": p.company.Id, "name": "Unfiled Agency",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	_, data = p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "period_start": "2026-06-01", "period_end": "2026-06-30"
	}`, unfiledAgency.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	draft := decodeJSON[ledger.TaxFiling](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, draft.ID), `{
		"payment_date":"2026-06-15","direction":"outgoing","bank_account_id":7001,"net_amount_cents":100
	}`, p.ownerTok, http.StatusBadRequest)
}

// TestWebTaxReturnsPaymentsShowRow proves payment detail, post, update and
// void under the payment lease.
func TestWebTaxReturnsPaymentsShowRow(t *testing.T) {
	p := newPagesEnv(t)
	returned := p.filedTaxReturn(t, "TR-PAY-2")
	_, data := p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), `{
		"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,
		"net_amount_cents":500,"post":false
	}`, p.ownerTok, http.StatusCreated)
	payment := decodeJSON[ledger.TaxPayment](t, data)
	if payment.Status != "draft" {
		t.Fatalf("draft payment = %+v", payment)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), "", p.ownerTok, http.StatusOK)
	loaded := decodeJSON[ledger.TaxPayment](t, data)
	if loaded.ID != payment.ID || loaded.Net != 500 {
		t.Fatalf("payment detail = %+v", loaded)
	}
	record := ledgerRecord(t, p.app, ledger.CollectionTaxReturnPayments, payment.ID)
	editor, _ := p.createStaffMember(p.company, "Payment Editor", "tax-payment-editor@example.test", auth.RoleOwner, nil)
	token, headers := p.acquireLease(t, editor, editlock.ResourceTaxReturnPayments, record.Id)
	update := fmt.Sprintf(`{"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,"net_amount_cents":700,"notes":"Q2 sales tax"}`)
	p.do(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), update, p.ownerTok, http.StatusLocked)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments/%d/actions/post", p.base, returned.ID, payment.ID), `{}`, p.ownerTok, http.StatusLocked)
	p.do(t, http.MethodDelete, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), "", p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), update, p.ownerTok, headers, http.StatusOK)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments/%d/actions/post", p.base, returned.ID, payment.ID), `{}`, p.ownerTok, headers, http.StatusOK)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, token); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), "", p.ownerTok, http.StatusOK)
	posted := decodeJSON[ledger.TaxPayment](t, data)
	if posted.Status != "posted" || posted.Net != 700 || posted.JournalEntryID == nil {
		t.Fatalf("posted payment = %+v", posted)
	}
	taxEntry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, *posted.JournalEntryID)
	var taxBankLines []*core.Record
	taxBankLines, err := p.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry} && account = {:account}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": p.company.Id, "entry": taxEntry.Id, "account": p.bankAccount.Id})
	if err != nil || len(taxBankLines) != 1 || taxBankLines[0].GetString("memo") != "Tax payment: Q2 sales tax" {
		t.Fatalf("tax payment bank memo = %+v, err=%v", taxBankLines, err)
	}
	// An incoming refund carries the Tax refund label and its notes.
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), `{
		"payment_date":"2026-05-16","direction":"incoming","bank_account_id":7001,
		"net_amount_cents":100,"notes":"Q2 refund","post":true
	}`, p.ownerTok, http.StatusCreated)
	refund := decodeJSON[ledger.TaxPayment](t, data)
	refundEntry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, *refund.JournalEntryID)
	refundLines, err := p.app.FindRecordsByFilter(ledger.CollectionJournalLines,
		"company = {:company} && journal_entry = {:entry} && account = {:account}",
		"line_order,public_id", 0, 0,
		dbx.Params{"company": p.company.Id, "entry": refundEntry.Id, "account": p.bankAccount.Id})
	if err != nil || len(refundLines) != 1 || refundLines[0].GetString("memo") != "Tax refund: Q2 refund" {
		t.Fatalf("tax refund bank memo = %+v, err=%v", refundLines, err)
	}

	// Void a posted payment: it is not deletable and needs a reason-free void.
	p.do(t, http.MethodDelete, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), "", p.ownerTok, http.StatusOK)
	voided := decodeJSON[ledger.TaxPayment](t, data)
	if voided.Status != "void" || voided.VoidedAt == nil {
		t.Fatalf("voided payment = %+v", voided)
	}
	p.do(t, http.MethodDelete, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, payment.ID), "", p.ownerTok, http.StatusConflict)
	// A payment under another return is a missing payment.
	other := p.filedTaxReturn(t, "TR-PAY-3")
	p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, other.ID, payment.ID), "", p.ownerTok, http.StatusNotFound)
}

// TestWebCustomerStatementRow proves the open-invoice preview and the activity
// preview over the report API, with totals that tie to AR.
func TestWebCustomerStatementRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/invoices", fmt.Sprintf(`{
		"contact_id": %d, "invoice_no": "INV-STMT-1", "invoice_date": "2026-01-10",
		"due_date": "2026-02-10", "memo": "January", "customer_po": "PO-1",
		"lines": [{"account_id": 7008, "quantity": "1", "unit_price_cents": 10000}]
	}`, p.customer.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	invoice := decodeJSON[ledger.InvoiceResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", p.base, invoice.ID), "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodPost, p.base+"/invoices", fmt.Sprintf(`{
		"contact_id": %d, "invoice_no": "INV-STMT-2", "invoice_date": "2026-03-05",
		"due_date": "2026-04-05", "memo": "March",
		"lines": [{"account_id": 7008, "quantity": "1", "unit_price_cents": 4000}]
	}`, p.customer.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	invoice2 := decodeJSON[ledger.InvoiceResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", p.base, invoice2.ID), "", p.ownerTok, http.StatusOK)
	// Open invoices with a start date: January's balance becomes forward.
	_, data = p.do(t, http.MethodGet, p.base+"/reports/contact-statement/7104?kind=ar&type=open-invoices&start=2026-02-01&end=2026-04-30", "", p.ownerTok, http.StatusOK)
	var result struct {
		Tables []struct {
			Columns []struct {
				Key string `json:"key"`
			} `json:"columns"`
			Rows []struct {
				Values map[string]any `json:"values"`
			} `json:"rows"`
			Totals map[string]any `json:"totals"`
		} `json:"tables"`
	}
	result = decodeJSON[struct {
		Tables []struct {
			Columns []struct {
				Key string `json:"key"`
			} `json:"columns"`
			Rows []struct {
				Values map[string]any `json:"values"`
			} `json:"rows"`
			Totals map[string]any `json:"totals"`
		} `json:"tables"`
	}](t, data)
	if len(result.Tables) != 1 {
		t.Fatalf("statement tables = %+v", result)
	}
	rows := result.Tables[0].Rows
	if len(rows) != 2 || rows[0].Values["type"] != "forward" || rows[0].Values["balance"].(float64) != 10000 {
		t.Fatalf("open invoice rows = %+v", rows)
	}
	if result.Tables[0].Totals["total_due"].(float64) != 14000 || result.Tables[0].Totals["balance_forward"].(float64) != 10000 {
		t.Fatalf("open invoice totals = %+v", result.Tables[0].Totals)
	}
	// Activity flavour stays the GL-backed running balance.
	_, data = p.do(t, http.MethodGet, p.base+"/reports/contact-statement/7104?kind=ar&type=activity&start=2026-01-01&end=2026-04-30", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"contact-statement"`) && !strings.Contains(string(data), `"tables"`) {
		t.Fatalf("activity statement = %s", data)
	}
	status, pdf, _ := p.doHeaders(t, http.MethodGet, p.base+"/customers/7104/statement/print?as_of=2026-04-30&start=", "", p.ownerTok, nil, http.StatusOK)
	if status != http.StatusOK || !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatalf("statement print status=%d", status)
	}
	p.do(t, http.MethodGet, "/api/lineledger/companies/other/reports/contact-statement/7104", "", p.ownerTok, http.StatusNotFound)
}

func (p *pagesEnv) seedPayrollCheque(t *testing.T, chequePublicID int64) {
	t.Helper()
	run := p.saveRecord("pay_runs", map[string]any{
		"public_id": 8300, "company": p.company.Id, "pay_run_no": "PR-8300", "pay_frequency": "monthly",
		"period_start": "2026-04-01", "period_end": "2026-04-30", "pay_date": "2026-04-30",
		"status": "posted", "net_cents": 50000,
	})
	contact := p.saveRecord(ledger.CollectionContacts, map[string]any{
		"public_id": 8301, "company": p.company.Id, "display_name": "Pat Employee",
		"is_employee": true, "is_active": true,
	})
	item := p.saveRecord("pay_run_items", map[string]any{
		"public_id": 8302, "company": p.company.Id, "pay_run": run.Id, "contact": contact.Id,
	})
	p.saveRecord("payroll_cheques", map[string]any{
		"public_id": chequePublicID, "company": p.company.Id, "pay_run": run.Id, "pay_run_item": item.Id,
		"payee_contact": contact.Id, "bank_account": p.bankAccount.Id, "cheque_no": "9001",
		"cheque_date": "2026-04-30", "payee_name": "Pat Employee", "status": "posted", "amount_cents": 50000,
	})
}

// TestWebPayrollChequesPrintRow proves the payroll cheque PDF route renders a
// real PDF for the company and refuses another company's cheque number.
func TestWebPayrollChequesPrintRow(t *testing.T) {
	p := newPagesEnv(t)
	p.seedPayrollCheque(t, 8303)
	status, pdf, header := p.doHeaders(t, http.MethodGet, p.base+"/payroll-cheques/8303/print", "", p.ownerTok, nil, http.StatusOK)
	if status != http.StatusOK || !bytes.HasPrefix(pdf, []byte("%PDF-")) || !strings.Contains(header.Get("Content-Type"), "application/pdf") {
		t.Fatalf("payroll cheque print status=%d type=%s", status, header.Get("Content-Type"))
	}
	assertPrintedChequeText(t, pdf, "Pat Employee", "**500.00", "*****Five Hundred and 00/100", "Net pay PR-8300")
	assertPrintedChequeField(t, pdf, 72, 633.48, "Pat Employee")
	assertPrintedChequeField(t, pdf, 495, 709.68, "2")
	assertPrintedChequeField(t, pdf, 36, 298.68, "Chequing")
	other := p.saveRecord("companies", map[string]any{
		"name": "Other", "slug": "other", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	_, otherToken := p.createStaffMember(other, "Other Owner", "payroll-other@example.test", auth.RoleOwner, nil)
	p.do(t, http.MethodGet, "/api/lineledger/companies/other/payroll-cheques/8303/print", "", otherToken, http.StatusNotFound)
	p.do(t, http.MethodGet, p.base+"/payroll-cheques/99999/print", "", p.ownerTok, http.StatusNotFound)
}

// TestExportPayrollChequePDFRow proves the same single renderer produces the
// downloadable payroll cheque artifact with the cheque number in the body.
func TestExportPayrollChequePDFRow(t *testing.T) {
	p := newPagesEnv(t)
	p.seedPayrollCheque(t, 8304)
	_, pdf, header := p.doHeaders(t, http.MethodGet, p.base+"/payroll-cheques/8304/print", "", p.ownerTok, nil, http.StatusOK)
	if !strings.Contains(header.Get("Content-Disposition"), "payroll-cheque-9001.pdf") {
		t.Fatalf("cheque number missing from PDF filename=%s bytes=%d", header.Get("Content-Disposition"), len(pdf))
	}
	if !strings.Contains(header.Get("Content-Disposition"), "inline") {
		t.Fatalf("payroll cheque disposition = %s", header.Get("Content-Disposition"))
	}
}

func (p *pagesEnv) uploadStatement(t *testing.T, filename, content, options string, want int) []byte {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", filename)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := part.Write([]byte(content)); err != nil {
		t.Fatal(err)
	}
	if err := writer.WriteField("options", options); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodPost, p.server.URL+p.base+"/bank-statement-imports", &body)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", writer.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+p.ownerTok)
	res, err := p.server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(res.Body)
	if res.StatusCode != want {
		t.Fatalf("upload status=%d want %d body=%s", res.StatusCode, want, buf.String())
	}
	return buf.Bytes()
}

// TestJobProcessBankStatementImportRow: Laravel dispatches this job with
// dispatchSync at both call sites, so the upload request parses the file, a
// malformed file is refused, and a committed import is never posted again.
func TestJobProcessBankStatementImportRow(t *testing.T) {
	p := newPagesEnv(t)
	const source = "Date,Description,Amount\n2026-05-01,Job line,10.00\n"
	data := p.uploadStatement(t, "job.csv", source, `{"account_id":7010}`, http.StatusCreated)
	parsed := decodeJSON[ledger.BankStatementImportResult](t, data)
	if len(parsed.Lines) != 1 || parsed.Lines[0].AmountCents != 1000 {
		t.Fatalf("parsed import = %+v", parsed)
	}
	p.uploadStatement(t, "job.csv", "\x00\x01not a statement", `{"account_id":7010}`, http.StatusUnprocessableEntity)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-imports/%d/matches", p.base, parsed.ID), `{}`, p.ownerTok, http.StatusOK)
	commit := fmt.Sprintf("%s/bank-statement-imports/%d/commit", p.base, parsed.ID)
	p.do(t, http.MethodPost, commit, `{}`, p.ownerTok, http.StatusOK)
	before, _ := p.app.FindAllRecords(ledger.CollectionJournalEntries)
	p.doAny(t, http.MethodPost, commit, `{}`, p.ownerTok)
	after, _ := p.app.FindAllRecords(ledger.CollectionJournalEntries)
	if len(after) != len(before) {
		t.Fatalf("committed import posted twice: %d -> %d entries", len(before), len(after))
	}
}

// TestFeatureBankingRow proves transfer pairing in every guard case, its undo,
// reconciliation CSV/XLSX/PDF exports and the saved account preference.
func TestFeatureBankingRow(t *testing.T) {
	p := newPagesEnv(t)
	// A clean pair: an outflow on one bank account and an equal inflow on another.
	_, outLines := p.addReviewImport(t, 8201, "committed", reviewLineSeed{date: "2026-05-01", amount: -5000, description: "Transfer out"})
	_, inLines := p.addReviewImport(t, 8202, "committed", reviewLineSeed{date: "2026-05-02", amount: 5000, description: "Transfer in"})
	_, data := p.do(t, http.MethodGet, p.base+"/bank-statement-review/transfer-pairs", "", p.ownerTok, http.StatusOK)
	var pairs struct {
		Items []struct {
			OutID int64 `json:"out_id"`
			InID  int64 `json:"in_id"`
		} `json:"items"`
	}
	pairs = decodeJSON[struct {
		Items []struct {
			OutID int64 `json:"out_id"`
			InID  int64 `json:"in_id"`
		} `json:"items"`
	}](t, data)
	if len(pairs.Items) != 1 || pairs.Items[0].OutID != outLines[0].GetInt64("public_id") || pairs.Items[0].InID != inLines[0].GetInt64("public_id") {
		t.Fatalf("transfer suggestion = %+v", pairs)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		outLines[0].GetInt64("public_id"), inLines[0].GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	transfer := decodeJSON[ledger.TransferResult](t, data)
	if transfer.Status != "posted" || transfer.JournalEntryID == 0 {
		t.Fatalf("paired transfer = %+v", transfer)
	}
	entry := ledgerRecord(t, p.app, ledger.CollectionJournalEntries, transfer.JournalEntryID)
	lines, _ := p.app.FindRecordsByFilter(ledger.CollectionJournalLines, "journal_entry = {:entry}", "public_id", 10, 0, dbx.Params{"entry": entry.Id})
	var debit, credit ledger.Cents
	for _, line := range lines {
		debit += ledger.Cents(line.GetInt64("debit_cents"))
		credit += ledger.Cents(line.GetInt64("credit_cents"))
	}
	if debit != 5000 || credit != 5000 || len(lines) != 2 {
		t.Fatalf("transfer journal debit=%d credit=%d lines=%d", debit, credit, len(lines))
	}
	for _, line := range append(outLines, inLines...) {
		reloaded := ledgerRecord(t, p.app, ledger.CollectionBankStatementLines, line.GetInt64("public_id"))
		if reloaded.GetString("match_status") != "created" || reloaded.GetString("created_journal_entry") == "" {
			t.Fatalf("paired line not stamped: %+v", reloaded)
		}
	}
	// Undo posts an exact reversal and reopens nothing.
	p.do(t, http.MethodPost, fmt.Sprintf("%s/transfers/%d/actions/void", p.base, transfer.ID), "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, fmt.Sprintf("%s/transfers/%d", p.base, transfer.ID), "", p.ownerTok, http.StatusOK)
	if voided := decodeJSON[ledger.TransferResult](t, data); voided.Status != "voided" {
		t.Fatalf("voided transfer = %+v", voided)
	}
	// Guards: already matched, excluded, staged, same account, unequal and a
	// date gap beyond the matcher window.
	_, matchedOut := p.addReviewImport(t, 8203, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Matched", status: "matched"})
	_, matchedIn := p.addReviewImport(t, 8204, "committed", reviewLineSeed{date: "2026-05-01", amount: 1000, description: "Matched in", status: "matched"})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		matchedOut[0].GetInt64("public_id"), matchedIn[0].GetInt64("public_id")), p.ownerTok, http.StatusConflict)
	_, ignoredOut := p.addReviewImport(t, 8205, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Ignored", status: "ignored"})
	_, ignoredIn := p.addReviewImport(t, 8206, "committed", reviewLineSeed{date: "2026-05-01", amount: 1000, description: "Ignored in"})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		ignoredOut[0].GetInt64("public_id"), ignoredIn[0].GetInt64("public_id")), p.ownerTok, http.StatusConflict)
	_, stagedOut := p.addReviewImport(t, 8207, "parsed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Staged"})
	_, stagedIn := p.addReviewImport(t, 8208, "committed", reviewLineSeed{date: "2026-05-01", amount: 1000, description: "Staged in"})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		stagedOut[0].GetInt64("public_id"), stagedIn[0].GetInt64("public_id")), p.ownerTok, http.StatusConflict)
	_, sameA := p.addReviewImport(t, 8209, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Same out"})
	_, sameB := p.addReviewImport(t, 8209, "committed", reviewLineSeed{date: "2026-05-01", amount: 1000, description: "Same in"})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		sameA[0].GetInt64("public_id"), sameB[0].GetInt64("public_id")), p.ownerTok, http.StatusBadRequest)
	_, unequalOut := p.addReviewImport(t, 8210, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Unequal out"})
	_, unequalIn := p.addReviewImport(t, 8211, "committed", reviewLineSeed{date: "2026-05-01", amount: 900, description: "Unequal in"})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		unequalOut[0].GetInt64("public_id"), unequalIn[0].GetInt64("public_id")), p.ownerTok, http.StatusBadRequest)
	_, gapOut := p.addReviewImport(t, 8212, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Gap out"})
	_, gapIn := p.addReviewImport(t, 8213, "committed", reviewLineSeed{date: "2026-05-09", amount: 1000, description: "Gap in"})
	_, data = p.do(t, http.MethodGet, p.base+"/bank-statement-review/transfer-pairs", "", p.ownerTok, http.StatusOK)
	if strings.Contains(string(data), `"out_id":910`+`20`) || strings.Contains(string(data), "Gap out") {
		t.Fatalf("date-gap pair suggested: %s", data)
	}
	// Other currency cannot be paired without the FX transfer form.
	usd := p.insertAccount(p.company, 8214, "USDBANK", "USD Bank", "asset", "bank", "debit", "USD")
	usdImp := p.saveRecord("bank_statement_imports", map[string]any{
		"public_id": 18214, "company": p.company.Id, "account": usd.Id, "source_format": "csv",
		"status": "committed", "line_count": 1,
	})
	usdLine := p.saveRecord("bank_statement_lines", map[string]any{
		"public_id": 91401, "company": p.company.Id, "bank_statement_import": usdImp.Id,
		"account": usd.Id, "line_order": 0, "txn_date": "2026-05-01", "amount_cents": 1000,
		"description": "USD in", "fingerprint": "usd-line", "match_status": "unmatched",
	})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		unequalOut[0].GetInt64("public_id"), usdLine.GetInt64("public_id")), p.ownerTok, http.StatusBadRequest)
	// Lock date refuses the pairing when the reversal period is closed.
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		gapOut[0].GetInt64("public_id"), gapIn[0].GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	p.company.Set("lock_date", "2026-05-31")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	_, lockOut := p.addReviewImport(t, 8215, "committed", reviewLineSeed{date: "2026-05-10", amount: -700, description: "Locked out"})
	_, lockIn := p.addReviewImport(t, 8216, "committed", reviewLineSeed{date: "2026-05-10", amount: 700, description: "Locked in"})
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		lockOut[0].GetInt64("public_id"), lockIn[0].GetInt64("public_id")), p.ownerTok, http.StatusLocked)
	p.company.Set("lock_date", "")
	_ = p.app.Save(p.company)
	// Reconciliation exports and the saved account preference.
	_, data = p.do(t, http.MethodPost, p.base+"/bank-reconciliations", `{
		"account_id": 7010, "statement_date": "2026-05-31", "ending_balance_cents": 0
	}`, p.ownerTok, http.StatusCreated)
	var createdRec struct {
		ID int64 `json:"id"`
	}
	createdRec = decodeJSON[struct {
		ID int64 `json:"id"`
	}](t, data)
	if createdRec.ID == 0 {
		t.Fatalf("reconciliation has no id: %s", data)
	}
	reconciliationID := createdRec.ID
	for _, format := range []string{"csv", "xlsx", "pdf"} {
		_, body, header := p.doHeaders(t, http.MethodGet, fmt.Sprintf("%s/bank-reconciliations/%d/export/%s", p.base, reconciliationID, format), "", p.ownerTok, nil, http.StatusOK)
		if len(body) < 20 || !strings.Contains(header.Get("Content-Disposition"), "reconciliation-") {
			t.Fatalf("%s export body=%d disposition=%s", format, len(body), header.Get("Content-Disposition"))
		}
		switch format {
		case "csv":
			if !strings.HasPrefix(string(body), "Account,") {
				t.Fatalf("csv head = %q", string(body[:min(40, len(body))]))
			}
		case "xlsx":
			if !bytes.HasPrefix(body, []byte("PK")) {
				t.Fatalf("xlsx is not a zip: %q", body[:min(8, len(body))])
			}
		case "pdf":
			if !bytes.HasPrefix(body, []byte("%PDF-")) {
				t.Fatalf("pdf header = %q", body[:min(8, len(body))])
			}
		}
	}
	p.do(t, http.MethodPut, p.base+"/banking/last-account", `{"account_id":7001}`, p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, p.base+"/banking/last-account", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"account_id":7001`) {
		t.Fatalf("last account = %s", data)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/bank-reconciliations", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"selected_account_id":7001`) && !strings.Contains(string(data), `"account_id":7001`) {
		t.Fatalf("workspace ignored last account: %s", data)
	}
	p.do(t, http.MethodGet, p.base+"/banking/last-account", "", p.ownerTok, http.StatusOK)
}

// TestFeatureFixedAssetsRow proves asset categories, the register, depreciation
// drafts and disposal in one feature flow.
func TestFeatureFixedAssetsRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/asset-categories", `{
		"name": "Machinery", "asset_account_id": 7004,
		"accum_depreciation_account_id": 7005, "depreciation_expense_account_id": 7006,
		"default_useful_life_months": 24
	}`, p.ownerTok, http.StatusCreated)
	category := decodeJSON[ledger.AssetCategoryResult](t, data)
	_, data = p.do(t, http.MethodGet, p.base+"/asset-categories", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), "Machinery") {
		t.Fatalf("categories = %s", data)
	}
	_, data = p.do(t, http.MethodPost, p.base+"/assets", fmt.Sprintf(`{
		"asset_category_id": %d, "asset_no": "FA-FEAT", "name": "Lathe",
		"asset_account_id": 7004, "accum_depreciation_account_id": 7005,
		"depreciation_expense_account_id": 7006, "acquired_date": "2026-01-01",
		"in_service_date": "2026-01-01", "cost_cents": 24000, "useful_life_months": 24,
		"auto_depreciate": true, "status": "active"
	}`, category.ID), p.ownerTok, http.StatusCreated)
	asset := decodeJSON[ledger.AssetResult](t, data)
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok, http.StatusOK)
	first := decodeJSON[ledger.AssetDepreciationResult](t, data)
	status, replay := p.doAny(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok)
	if status == http.StatusOK {
		var again ledger.AssetDepreciationResult
		_ = json.Unmarshal(replay, &again)
		if again.JournalEntryID != 0 && again.JournalEntryID != first.JournalEntryID {
			t.Fatalf("depreciation drafts not idempotent: %+v vs %+v", first, again)
		}
	}
	if err := p.service.GenerateDepreciationDrafts(context.Background(), p.actor, p.company.Id, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/assets/depreciation-drafts", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), "2026-02") {
		t.Fatalf("depreciation drafts = %s", data)
	}
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/dispose", p.base, asset.ID), `{
		"disposal_date":"2026-03-01","proceeds_cents":23000,"proceeds_account_id":7001,"gain_loss_account_id":7003
	}`, p.ownerTok, http.StatusOK)
	disposal := decodeJSON[ledger.AssetDisposalResult](t, data)
	if disposal.JournalEntryID == 0 {
		t.Fatalf("disposal = %+v", disposal)
	}
}

// TestFeatureTaxStatutoryRow proves filed returns lock their agency period for
// later postings and the US 1099 report remains available.
func TestFeatureTaxStatutoryRow(t *testing.T) {
	p := newPagesEnv(t)
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7460, "company": p.company.Id, "name": "Statutory Agency",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	taxCode := p.saveRecord("tax_codes", map[string]any{
		"public_id": 7461, "company": p.company.Id, "name": "State 6%", "code": "ST6",
		"rate": "6", "applies_to": "both", "is_recoverable": true, "is_active": true,
		"tax_agency": agency.Id,
	})
	_, data := p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id": %d, "tax_return_no": "TR-LOCK-1", "period_start": "2026-04-01",
		"period_end": "2026-04-30"
	}`, agency.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	returned := decodeJSON[ledger.TaxFiling](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/actions/post", p.base, returned.ID), `{"accepted_difference_cents":0}`, p.ownerTok, http.StatusOK)
	if err := p.app.ReloadCachedCollections(); err != nil {
		t.Fatal(err)
	}
	p.company.Set("address_country", "US")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	// A bill dated inside the filed agency period cannot post.
	_, data = p.do(t, http.MethodPost, p.base+"/bills", fmt.Sprintf(`{
		"contact_id": %d, "bill_type": "vendor", "bill_no": "LOCK-BILL", "bill_date": "2026-04-15",
		"due_date": "2026-04-30", "lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 1000,
		"tax_code_id": %d}]
	}`, p.vendorA.GetInt64("public_id"), taxCode.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	bill := decodeJSON[ledger.BillResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bills/%d/actions/post", p.base, bill.ID), "", p.ownerTok, http.StatusUnprocessableEntity)
	// The US 1099 summary still answers.
	_, data = p.do(t, http.MethodGet, p.base+"/reports/1099-summary?year=2025", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"tables"`) {
		t.Fatalf("1099 report = %s", data)
	}
}

// TestFeaturePurchasesAPRow proves the purchases/AP family — purchase orders,
// bills, payments, expenses, vendor credits, employee reimbursements and 1099 —
// is reachable and posts exact money.
func TestFeaturePurchasesAPRow(t *testing.T) {
	p := newPagesEnv(t)
	_, data := p.do(t, http.MethodPost, p.base+"/purchase-orders", fmt.Sprintf(`{
		"contact_id": %d, "po_no": "PO-FEAT-1", "po_date": "2026-05-01",
		"expected_date": "2026-05-15", "memo": "Stock",
		"lines": [{"account_id": 7003, "description": "Supplies", "quantity": "2", "unit_price_cents": 500}]
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	order := decodeJSON[ledger.PurchaseOrderResult](t, data)
	if order.PONo != "PO-FEAT-1" || order.TotalCents != 1000 {
		t.Fatalf("purchase order = %+v", order)
	}
	// Bill and payment were covered at the top of the file; here we create a
	// draft bill, post it and pay it in full.
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "AP-FEAT-1", "2026-05-02", 2000, true)
	p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-10",
		"paid_from_account_id": 7001, "amount_cents": 2000, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 2000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	// Pay-now expense.
	_, data = p.do(t, http.MethodPost, p.base+"/expenses", fmt.Sprintf(`{
		"payment_account_id": 7001, "expense_date": "2026-05-03", "payee_contact_id": %d,
		"payee_name": "Paper Co", "memo": "Courier",
		"lines": [{"account_id": 7003, "description": "Courier", "amount_cents": 450}]
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	expense := decodeJSON[ledger.ExpenseResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/expenses/%d/actions/post", p.base, expense.ID), `{}`, p.ownerTok, http.StatusOK)
	// Vendor credit posts against AP.
	_, data = p.do(t, http.MethodPost, p.base+"/vendor-credits", fmt.Sprintf(`{
		"contact_id": %d, "vendor_credit_no": "VC-FEAT-1", "vendor_credit_date": "2026-05-04",
		"lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 300}]
	}`, p.vendorA.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	credit := decodeJSON[ledger.VendorCreditResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/vendor-credits/%d/actions/post", p.base, credit.ID), "", p.ownerTok, http.StatusOK)
	// Employee reimbursement posts against the reimbursements payable account.
	_, data = p.do(t, http.MethodPost, p.base+"/reimbursements", fmt.Sprintf(`{
		"contact_id": %d, "bill_no": "REIM-FEAT-1", "bill_date": "2026-05-05", "due_date": "2026-05-20",
		"lines": [{"account_id": 7003, "quantity": "1", "unit_price_cents": 600}]
	}`, p.employee.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	reimbursement := decodeJSON[ledger.BillResult](t, data)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/reimbursements/%d/actions/post", p.base, reimbursement.ID), "", p.ownerTok, http.StatusOK)
	// 1099 summary is the US report and needs the US company address.
	p.company.Set("address_country", "US")
	if err := p.app.Save(p.company); err != nil {
		t.Fatal(err)
	}
	p.vendorA.Set("track_1099", true)
	if err := p.app.Save(p.vendorA); err != nil {
		t.Fatal(err)
	}
	_, data = p.do(t, http.MethodGet, p.base+"/reports/1099-summary?year=2026&all=1", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), "Paper Co") {
		t.Fatalf("1099 summary = %s", data)
	}
}

type registeredRoute struct {
	Method string
	Path   string
}

func walkRouterRoutes(t *testing.T, routerValue *router.Router[*core.RequestEvent]) []registeredRoute {
	t.Helper()
	var out []registeredRoute
	var walk func(v reflect.Value, prefix string)
	walk = func(v reflect.Value, prefix string) {
		if v.Kind() == reflect.Ptr {
			v = v.Elem()
		}
		prefix += v.FieldByName("Prefix").String()
		children := v.FieldByName("children")
		if !children.IsValid() {
			return
		}
		children = reflect.NewAt(children.Type(), unsafe.Pointer(children.UnsafeAddr())).Elem()
		for i := 0; i < children.Len(); i++ {
			child := reflect.NewAt(children.Index(i).Type(), unsafe.Pointer(children.Index(i).UnsafeAddr())).Elem()
			value := child.Interface()
			switch route := value.(type) {
			case *router.Route[*core.RequestEvent]:
				out = append(out, registeredRoute{Method: route.Method, Path: prefix + route.Path})
			case *router.RouterGroup[*core.RequestEvent]:
				walk(reflect.ValueOf(route), prefix)
			}
		}
	}
	walk(reflect.ValueOf(routerValue.RouterGroup), "")
	return out
}

// TestBillingPagesIsolationRow enumerates every registered route used by these
// pages, fails when one is missing from this test, and proves another company's
// slug, ids, body fields, filters and nested parents cannot reach the data.
func TestBillingPagesIsolationRow(t *testing.T) {
	p := newPagesEnv(t)
	// Build one fixture of every id the routes take.
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "ISO-BILL", "2026-05-01", 1000, true)
	_, data := p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id": %d, "payment_type": "vendor", "payment_date": "2026-05-02",
		"paid_from_account_id": 7001, "amount_cents": 1000, "post": true,
		"applications": [{"bill_id": %d, "amount_cents": 1000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusOK)
	payment := decodeJSON[ledger.BillPaymentResult](t, data)
	_, data = p.do(t, http.MethodPost, p.base+"/assets", `{
		"asset_no":"ISO-ASSET","name":"Isolated","asset_account_id":7004,
		"accum_depreciation_account_id":7005,"depreciation_expense_account_id":7006,
		"acquired_date":"2026-01-01","cost_cents":1000,"useful_life_months":12
	}`, p.ownerTok, http.StatusCreated)
	asset := decodeJSON[ledger.AssetResult](t, data)
	_, data = p.do(t, http.MethodPost, p.base+"/asset-categories", `{
		"name":"Iso category","asset_account_id":7004,
		"accum_depreciation_account_id":7005,"depreciation_expense_account_id":7006,
		"default_useful_life_months":12
	}`, p.ownerTok, http.StatusCreated)
	category := decodeJSON[ledger.AssetCategoryResult](t, data)
	_, data = p.do(t, http.MethodPost, p.base+"/transfers", `{
		"transfer_no":"ISO-TR","transfer_date":"2026-05-02","from_account_id":7001,
		"to_account_id":7010,"from_amount_cents":100,"to_amount_cents":100
	}`, p.ownerTok, http.StatusCreated)
	transfer := decodeJSON[ledger.TransferResult](t, data)
	imp, lines := p.addReviewImport(t, 8230, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Iso line"})
	_ = imp
	agency := p.saveRecord("tax_agencies", map[string]any{
		"public_id": 7470, "company": p.company.Id, "name": "Iso Agency",
		"liability_account": p.taxPayable.Id, "is_active": true,
	})
	_, data = p.do(t, http.MethodPost, p.base+"/tax-returns/drafts", fmt.Sprintf(`{
		"tax_agency_id":%d,"tax_return_no":"ISO-TR-1","period_start":"2026-04-01","period_end":"2026-04-30"
	}`, agency.GetInt64("public_id")), p.ownerTok, http.StatusCreated)
	returned := decodeJSON[ledger.TaxFiling](t, data)
	filed := p.filedTaxReturn(t, "ISO-TR-FILED")
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, filed.ID), `{
		"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,"net_amount_cents":100,"post":false
	}`, p.ownerTok, http.StatusCreated)
	taxPayment := decodeJSON[ledger.TaxPayment](t, data)
	_, data = p.do(t, http.MethodPost, p.base+"/bank-reconciliations", `{
		"account_id":7010,"statement_date":"2026-05-31","ending_balance_cents":0
	}`, p.ownerTok, http.StatusCreated)
	rec := decodeJSON[struct {
		ID int64 `json:"id"`
	}](t, data)
	p.seedPayrollCheque(t, 8401)

	// Every route under the company namespace that belongs to this slice must be
	// in the explicit allowlist below. A newly mounted route fails this test.
	allow := map[string]bool{}
	for _, path := range []string{
		"/bill-payments", "/bill-payments/options", "/bill-payments/{id}", "/bill-payments/options",
		"/bill-payments/batch", "/bill-payments/{id}/print", "/bill-payments/{id}/print-cheque", "/bill-payments/{id}/actions/{action}",
		"/bills/duplicate", "/bills", "/bills/options", "/bills/{id}", "/bills/{id}/print", "/bills/{id}/actions/{action}",
		"/bill-payment-applications", "/bill-payment-applications/{id}",
		"/assets", "/assets/source-prefill", "/assets/{id}", "/assets/depreciation-drafts", "/assets/{id}/actions/{action}",
		"/assets/{id}/actions/archive", "/assets/{id}/actions/restore",
		"/assets/{id}/actions/depreciate", "/assets/{id}/actions/dispose",
		"/asset-categories", "/asset-categories/{id}",
		"/transfers", "/transfers/{id}", "/transfers/{id}/actions/{action}",
		"/accounts/{id}/register", "/banking/register/accounts",
		"/bank-statement-review", "/bank-statement-review/transfer-pairs",
		"/bank-statement-lines/{id}/actions/exclude", "/bank-statement-lines/{id}/bill-suggestion",
		"/bank-statement-lines/{id}/split", "/bank-statement-lines/actions/bulk-categorize",
		"/bank-statement-lines/actions/bulk-excluded", "/bank-statement-lines/{id}/record",
		"/bank-statement-lines/{id}/open-bills",
		"/bank-statement-imports", "/bank-statement-imports/{id}", "/bank-statement-imports/{id}/original",
		"/bank-statement-imports/{id}/mapping", "/bank-statement-imports/{id}/matches",
		"/bank-statement-imports/{id}/matches/confirm", "/bank-statement-imports/{id}/commit",
		"/bank-statement-imports/{id}/unconfirmed-suggestions",
		"/bank-reconciliations", "/bank-reconciliations/{id}", "/bank-reconciliations/{id}/details",
		"/bank-reconciliations/{id}/marked-lines", "/bank-reconciliations/{id}/actions/{action}",
		"/bank-reconciliations/{id}/export/{format}",
		"/bank-reconciliations/statement-metadata",
		"/banking/last-account",
		"/bank-rules", "/bank-rules/{id}", "/bank-rules/options", "/bank-rules/from-statement-line",
		"/tax-returns", "/tax-returns/drafts", "/tax-returns/options", "/tax-returns/preview",
		"/tax-returns/{id}", "/tax-returns/{id}/actions/{action}",
		"/tax-returns/{id}/payments", "/tax-returns/{id}/payments/{payment}",
		"/tax-returns/{id}/payments/{payment}/actions/post",
		"/tax-returns/{id}/actions/post", "/tax-returns/{id}/actions/file", "/tax-returns/{id}/actions/void",
		"/tax-agencies", "/tax-codes",
		"/reimbursements", "/reimbursements/options", "/reimbursements/{id}", "/reimbursements/{id}/print", "/reimbursements/{id}/actions/{action}",
		"/reimbursements/{id}/payments", "/reimbursements/{id}/payments/{payment}",
		"/reimbursements/{id}/payments/{payment}/actions/post",
		"/purchase-orders", "/purchase-orders/{id}", "/purchase-orders/{id}/print", "/purchase-orders/{id}/actions/{action}",
		"/vendor-credits", "/vendor-credits/{id}", "/vendor-credits/{id}/print", "/vendor-credits/{id}/actions/{action}",
		"/expenses", "/expenses/options", "/expenses/{id}", "/expenses/{id}/actions/{action}",
		"/expenses/{id}/actions/post", "/expenses/{id}/actions/void",
		"/payroll-cheques/{id}/print", "/payroll-cheques/{id}/actions/{action}",
		"/customers/{id}/statement", "/customers/{id}/statement/print", "/customers/{id}/statement/download", "/customers/{id}/statement/email",
		"/customer-receipts", "/customer-receipts/{id}", "/customer-receipts/{id}/print", "/customer-receipts/{id}/actions/{action}",
		"/reports/contact-statement/{contact}", "/reports/contact-statement/{contact}/export/{format}",
	} {
		allow[path] = true
	}
	prefix := web.APIPrefix + "/companies/{slug}"
	discovered := 0
	for _, route := range walkRouterRoutes(t, p.router) {
		if !strings.HasPrefix(route.Path, prefix) {
			continue
		}
		path := strings.TrimPrefix(route.Path, prefix)
		if !strings.HasPrefix(path, "/bill") && !strings.HasPrefix(path, "/asset") &&
			!strings.HasPrefix(path, "/transfer") && !strings.HasPrefix(path, "/bank") &&
			!strings.HasPrefix(path, "/tax-") && !strings.HasPrefix(path, "/reimburse") &&
			!strings.HasPrefix(path, "/purchase-order") && !strings.HasPrefix(path, "/vendor-credit") &&
			!strings.HasPrefix(path, "/expense") && !strings.HasPrefix(path, "/payroll-cheque") &&
			!strings.HasPrefix(path, "/customer") && !strings.HasPrefix(path, "/accounts/") &&
			!strings.HasPrefix(path, "/reports/contact-statement") {
			continue
		}
		discovered++
		if !allow[path] {
			t.Fatalf("route %s %s is not listed in the isolation test", route.Method, route.Path)
		}
	}
	if discovered < 50 {
		t.Fatalf("only %d slice routes discovered; enumeration is broken", discovered)
	}

	other := p.saveRecord("companies", map[string]any{
		"name": "Other", "slug": "other", "active": true, "currency_code": "CAD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	_, otherToken := p.createStaffMember(other, "Other Owner", "isolation-other@example.test", auth.RoleOwner, nil)
	otherBase := "/api/lineledger/companies/other"
	details := []struct{ method, path string }{
		{http.MethodGet, fmt.Sprintf("/bills/%d", bill.ID)},
		{http.MethodGet, fmt.Sprintf("/bill-payments/%d", payment.ID)},
		{http.MethodGet, fmt.Sprintf("/bill-payments/%d/print", payment.ID)},
		{http.MethodGet, fmt.Sprintf("/bill-payments/%d/print-cheque", payment.ID)},
		{http.MethodGet, fmt.Sprintf("/assets/%d", asset.ID)},
		{http.MethodPost, fmt.Sprintf("/assets/%d/actions/archive", asset.ID)},
		{http.MethodPost, fmt.Sprintf("/assets/%d/actions/restore", asset.ID)},
		{http.MethodDelete, fmt.Sprintf("/assets/%d", asset.ID)},
		{http.MethodGet, fmt.Sprintf("/asset-categories/%d", category.ID)},
		{http.MethodGet, fmt.Sprintf("/transfers/%d", transfer.ID)},
		{http.MethodGet, fmt.Sprintf("/tax-returns/%d", returned.ID)},
		{http.MethodGet, fmt.Sprintf("/tax-returns/%d/payments/%d", filed.ID, taxPayment.ID)},
		{http.MethodGet, fmt.Sprintf("/bank-reconciliations/%d", rec.ID)},
		{http.MethodGet, fmt.Sprintf("/bank-reconciliations/%d/export/csv", rec.ID)},
		{http.MethodGet, fmt.Sprintf("/bank-statement-imports/%d", imp.GetInt64("public_id"))},
		{http.MethodGet, fmt.Sprintf("/bank-statement-lines/%d/open-bills?contact_id=%d", lines[0].GetInt64("public_id"), p.vendorA.GetInt64("public_id"))},
		{http.MethodGet, fmt.Sprintf("/payroll-cheques/%d/print", 8401)},
		{http.MethodGet, "/accounts/7001/register"},
	}
	for _, probe := range details {
		p.do(t, probe.method, otherBase+probe.path, "", otherToken, http.StatusNotFound)
	}
	// Cross-company body ids are refused rather than resolved into this tenant.
	crossBody := []struct{ method, path, body string }{
		{http.MethodPost, "/bills", fmt.Sprintf(`{"contact_id":%d,"bill_no":"X","bill_date":"2026-05-01","due_date":"2026-05-02","lines":[]}`, p.vendorA.GetInt64("public_id"))},
		{http.MethodPost, "/bill-payments", fmt.Sprintf(`{"contact_id":%d,"payment_date":"2026-05-01","paid_from_account_id":7001,"amount_cents":100}`, p.vendorA.GetInt64("public_id"))},
		{http.MethodPost, "/assets", `{"name":"X","asset_account_id":7004,"accum_depreciation_account_id":7005,"depreciation_expense_account_id":7006,"acquired_date":"2026-01-01","cost_cents":100,"useful_life_months":12}`},
		{http.MethodPost, "/transfers", `{"transfer_date":"2026-05-01","from_account_id":7001,"to_account_id":7010,"from_amount_cents":100,"to_amount_cents":100}`},
		{http.MethodPost, "/tax-returns/drafts", fmt.Sprintf(`{"tax_agency_id":%d,"period_start":"2026-04-01","period_end":"2026-04-30"}`, agency.GetInt64("public_id"))},
	}
	for _, probe := range crossBody {
		status, _ := p.doAny(t, probe.method, otherBase+probe.path, probe.body, otherToken)
		if status != http.StatusBadRequest && status != http.StatusNotFound && status != http.StatusUnprocessableEntity {
			t.Fatalf("cross-company body %s %s = %d", probe.method, probe.path, status)
		}
	}
	// Cross-company filters cannot resolve this company's account or contact.
	p.do(t, http.MethodGet, otherBase+"/bank-statement-review?account_id=7001", "", otherToken, http.StatusNotFound)
	p.do(t, http.MethodGet, otherBase+"/bill-payments/options?contact_id="+fmt.Sprintf("%d", p.vendorA.GetInt64("public_id")), "", otherToken, http.StatusNotFound)
	// A payment nested under the wrong tax return is a missing payment.
	p.do(t, http.MethodGet, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, taxPayment.ID), "", p.ownerTok, http.StatusNotFound)
}

// TestBillingPagesEditLeasesRow proves bill-payment post/void, tax-payment
// save/update/post/void, asset disposal/depreciation and bank-review writes all
// refuse another member's lease and pass with the holder's token.
func TestBillingPagesEditLeasesRow(t *testing.T) {
	p := newPagesEnv(t)
	editor, _ := p.createStaffMember(p.company, "Lease Editor", "leases-editor@example.test", auth.RoleOwner, nil)

	// Bill payment post and void.
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "LEASE-BILL", "2026-05-01", 1000, true)
	_, data := p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id":%d,"payment_type":"vendor","payment_date":"2026-05-02",
		"paid_from_account_id":7001,"amount_cents":1000,"post":false,
		"applications":[{"bill_id":%d,"amount_cents":1000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusCreated)
	bp := decodeJSON[ledger.BillPaymentResult](t, data)
	bpRecord := ledgerRecord(t, p.app, ledger.CollectionBillPayments, bp.ID)
	bpToken, bpH := p.acquireLease(t, editor, editlock.ResourceBillPayments, bpRecord.Id)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/post", p.base, bp.ID), "", p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/post", p.base, bp.ID), "", p.ownerTok, bpH, http.StatusOK)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/void", p.base, bp.ID), "", p.ownerTok, http.StatusLocked)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, bpToken); err != nil {
		t.Fatal(err)
	}
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bill-payments/%d/actions/void", p.base, bp.ID), "", p.ownerTok, http.StatusOK)

	// Tax payment save/update/post/void.
	returned := p.filedTaxReturn(t, "LEASE-TR")
	_, data = p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments", p.base, returned.ID), `{
		"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,"net_amount_cents":100,"post":false
	}`, p.ownerTok, http.StatusCreated)
	tp := decodeJSON[ledger.TaxPayment](t, data)
	tpRecord := ledgerRecord(t, p.app, ledger.CollectionTaxReturnPayments, tp.ID)
	tpToken, tpH := p.acquireLease(t, editor, editlock.ResourceTaxReturnPayments, tpRecord.Id)
	tpUpdate := `{"payment_date":"2026-05-15","direction":"outgoing","bank_account_id":7001,"net_amount_cents":200}`
	p.do(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, tp.ID), tpUpdate, p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPut, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, tp.ID), tpUpdate, p.ownerTok, tpH, http.StatusOK)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments/%d/actions/post", p.base, returned.ID, tp.ID), `{}`, p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/tax-returns/%d/payments/%d/actions/post", p.base, returned.ID, tp.ID), `{}`, p.ownerTok, tpH, http.StatusOK)
	p.do(t, http.MethodDelete, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, tp.ID), "", p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodDelete, fmt.Sprintf("%s/tax-returns/%d/payments/%d", p.base, returned.ID, tp.ID), "", p.ownerTok, tpH, http.StatusOK)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, tpToken); err != nil {
		t.Fatal(err)
	}

	// Asset depreciation and disposal.
	_, data = p.do(t, http.MethodPost, p.base+"/assets", `{
		"asset_no":"LEASE-FA","name":"Leased asset","asset_account_id":7004,
		"accum_depreciation_account_id":7005,"depreciation_expense_account_id":7006,
		"acquired_date":"2026-01-01","in_service_date":"2026-01-01","cost_cents":1200,
		"useful_life_months":12,"auto_depreciate":true,"status":"active"
	}`, p.ownerTok, http.StatusCreated)
	asset := decodeJSON[ledger.AssetResult](t, data)
	assetRecord := ledgerRecord(t, p.app, ledger.CollectionAssets, asset.ID)
	assetToken, assetH := p.acquireLease(t, editor, editlock.ResourceAssets, assetRecord.Id)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok, http.StatusLocked)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/dispose", p.base, asset.ID), `{"disposal_date":"2026-02-01","proceeds_cents":0,"gain_loss_account_id":7003}`, p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPost, fmt.Sprintf("%s/assets/%d/actions/depreciate", p.base, asset.ID), `{"period":"2026-01"}`, p.ownerTok, assetH, http.StatusOK)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, assetToken); err != nil {
		t.Fatal(err)
	}

	// Bank review writes.
	imp, lines := p.addReviewImport(t, 8240, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Lease review"})
	reviewToken, reviewH := p.acquireLease(t, editor, editlock.ResourceBankStatementImports, imp.Id)
	excludePath := fmt.Sprintf("%s/bank-statement-lines/%d/actions/exclude", p.base, lines[0].GetInt64("public_id"))
	p.do(t, http.MethodPost, excludePath, `{"excluded":true}`, p.ownerTok, http.StatusLocked)
	p.doHeaders(t, http.MethodPost, excludePath, `{"excluded":true}`, p.ownerTok, reviewH, http.StatusOK)
	p.do(t, http.MethodPost, fmt.Sprintf("%s/bank-statement-lines/%d/split", p.base, lines[0].GetInt64("public_id")), `{"splits":[{"account_id":7003,"amount_cents":1000}]}`, p.ownerTok, http.StatusLocked)
	_, inLines := p.addReviewImport(t, 8241, "committed", reviewLineSeed{date: "2026-05-01", amount: 1000, description: "Lease in"})
	// The locked import holds the incoming leg here, not the outgoing one.
	_, outLines := p.addReviewImport(t, 8242, "committed", reviewLineSeed{date: "2026-05-01", amount: -1000, description: "Lease out"})
	inImport, err := p.app.FindRecordById(ledger.CollectionBankStatementImports, inLines[0].GetString("bank_statement_import"))
	if err != nil {
		t.Fatal(err)
	}
	p.acquireLease(t, editor, editlock.ResourceBankStatementImports, inImport.Id)
	p.do(t, http.MethodPost, p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
		outLines[0].GetInt64("public_id"), inLines[0].GetInt64("public_id")), p.ownerTok, http.StatusLocked)
	if err := editlock.New(p.policy, nil).Release(p.app, editor.Id, reviewToken); err != nil {
		t.Fatal(err)
	}

	for _, resource := range []string{editlock.ResourceTaxReturns, editlock.ResourceTaxReturnPayments} {
		sections, ok := editlock.RequiredStaffSections(resource)
		if !ok || len(sections) != 1 || sections[0] != auth.SectionReports {
			t.Fatalf("%s lease sections = %v", resource, sections)
		}
	}
}

// A remembered account that was retired later must not lock the page, and a
// bad account id is never remembered.
func TestBankReconciliationRemembersOnlyUsableAccounts(t *testing.T) {
	p := newPagesEnv(t)
	base := p.base + "/bank-reconciliations"
	p.do(t, http.MethodGet, base+"?account_id=999999", "", p.ownerTok, http.StatusNotFound)
	_, data := p.do(t, http.MethodGet, p.base+"/banking/last-account", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"account_id":0`) {
		t.Fatalf("remembered a missing account: %s", data)
	}
	p.do(t, http.MethodGet, base+"?account_id=7001", "", p.ownerTok, http.StatusOK)
	_, data = p.do(t, http.MethodGet, p.base+"/banking/last-account", "", p.ownerTok, http.StatusOK)
	if !strings.Contains(string(data), `"account_id":7001`) {
		t.Fatalf("opened account was not remembered: %s", data)
	}
	account := ledgerRecord(t, p.app, ledger.CollectionAccounts, 7001)
	account.Set("is_active", false)
	account.Set("deleted_at", time.Now().UTC())
	if err := p.app.Save(account); err != nil {
		t.Fatal(err)
	}
	p.do(t, http.MethodGet, base, "", p.ownerTok, http.StatusOK)
}

// TestBillingPagesConcurrencyRow proves two posts of one bill and two transfer
// pairings sharing a statement line cannot both win or leave half a document.
func TestBillingPagesConcurrencyRow(t *testing.T) {
	p := newPagesEnv(t)
	bill := p.createBill(t, p.vendorA.GetInt64("public_id"), "RACE-BILL", "2026-05-01", 3000, true)
	_, paymentData := p.do(t, http.MethodPost, p.base+"/bill-payments", fmt.Sprintf(`{
		"contact_id":%d,"payment_type":"vendor","payment_date":"2026-05-02",
		"paid_from_account_id":7001,"amount_cents":3000,"post":false,
		"applications":[{"bill_id":%d,"amount_cents":3000}]
	}`, p.vendorA.GetInt64("public_id"), bill.ID), p.ownerTok, http.StatusCreated)
	payment := decodeJSON[ledger.BillPaymentResult](t, paymentData)
	race := func(path string, body string) (int, []byte) {
		req, _ := http.NewRequest(http.MethodPost, p.server.URL+path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+p.ownerTok)
		res, err := p.server.Client().Do(req)
		if err != nil {
			t.Error(err)
			return 0, nil
		}
		defer res.Body.Close()
		var buf bytes.Buffer
		_, _ = buf.ReadFrom(res.Body)
		return res.StatusCode, buf.Bytes()
	}
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins, conflicts := 0, 0
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			status, _ := race(fmt.Sprintf("%s/bill-payments/%d/actions/post", p.base, payment.ID), "")
			mu.Lock()
			defer mu.Unlock()
			switch status {
			case http.StatusOK:
				wins++
			case http.StatusConflict, http.StatusUnprocessableEntity:
				conflicts++
			}
		}()
	}
	wg.Wait()
	// Bill-payment posting is idempotent: both requests may answer 200, but
	// they must share one journal entry and never half-post.
	if wins+conflicts != 2 {
		t.Fatalf("bill post race wins=%d conflicts=%d", wins, conflicts)
	}
	paymentRecord := ledgerRecord(t, p.app, ledger.CollectionBillPayments, payment.ID)
	if paymentRecord.GetString("journal_entry") == "" || paymentRecord.GetString("status") != "posted" {
		t.Fatalf("payment post race left a half-posted payment: %+v", paymentRecord)
	}
	paymentEntries, _ := p.app.FindRecordsByFilter(ledger.CollectionJournalEntries,
		"company = {:company} && source_kind = 'bill_payment'", "public_id", 10, 0,
		dbx.Params{"company": p.company.Id})
	if len(paymentEntries) != 1 {
		t.Fatalf("payment post race produced %d payment entries", len(paymentEntries))
	}
	// Two pairings sharing one outflow: exactly one journal entry and one pair.
	_, out := p.addReviewImport(t, 8250, "committed", reviewLineSeed{date: "2026-05-02", amount: -4000, description: "Race out"})
	_, inA := p.addReviewImport(t, 8251, "committed", reviewLineSeed{date: "2026-05-02", amount: 4000, description: "Race in A"})
	_, inB := p.addReviewImport(t, 8252, "committed", reviewLineSeed{date: "2026-05-03", amount: 4000, description: "Race in B"})
	wins, conflicts = 0, 0
	for _, in := range [][]*core.Record{inA, inB} {
		wg.Add(1)
		go func(in []*core.Record) {
			defer wg.Done()
			status, _ := race(p.base+"/bank-statement-review/transfer-pairs", fmt.Sprintf(`{"out_id":%d,"in_id":%d}`,
				out[0].GetInt64("public_id"), in[0].GetInt64("public_id")))
			mu.Lock()
			defer mu.Unlock()
			switch status {
			case http.StatusCreated:
				wins++
			case http.StatusConflict, http.StatusBadRequest:
				conflicts++
			}
		}(in)
	}
	wg.Wait()
	if wins != 1 || conflicts != 1 {
		t.Fatalf("pairing race wins=%d conflicts=%d", wins, conflicts)
	}
	transfers, _ := p.app.FindAllRecords(ledger.CollectionTransfers)
	if len(transfers) != 1 {
		t.Fatalf("pairing race created %d transfers", len(transfers))
	}
}

// A card that owes money reads negative, at home and in another currency.
func TestWebRegisterCreditCardSigns(t *testing.T) {
	p := newPagesEnv(t)
	p.insertAccount(p.company, 7090, "2050", "Card", "liability", "credit_card", "credit", "")
	_, charge := p.postEntry(t, "2026-05-01", 7003, 7090, 5000, "Charge")
	p.postEntry(t, "2026-05-03", 7090, 7001, 2000, "Payment")
	if _, err := p.app.DB().NewQuery("UPDATE journal_lines SET cleared_at = '2026-05-01' WHERE company = {:company} AND public_id = {:line}").
		Bind(dbx.Params{"company": p.company.Id, "line": charge[7090]}).Execute(); err != nil {
		t.Fatal(err)
	}
	read := func(query string) ledger.AccountRegisterResult {
		t.Helper()
		_, data := p.do(t, http.MethodGet, p.base+"/accounts/7090/register"+query, "", p.ownerTok, http.StatusOK)
		return decodeJSON[ledger.AccountRegisterResult](t, data)
	}
	home := read("?from=2026-05-02")
	if home.OpeningBalanceCents != -5000 || home.ClosingBalanceCents != -3000 || home.LedgerBalanceCents != -3000 ||
		home.ClearedBalanceCents != -5000 || len(home.Entries) != 1 || home.Entries[0].RunningBalanceCents != -3000 {
		t.Fatalf("card register = %+v", home)
	}
	for _, query := range []string{
		"UPDATE accounts SET currency_code = 'EUR' WHERE company = {:company} AND public_id = 7090",
		"UPDATE journal_lines SET currency_code = 'EUR', foreign_credit_cents = 4000 WHERE company = {:company} AND public_id = {:line}",
	} {
		if _, err := p.app.DB().NewQuery(query).Bind(dbx.Params{"company": p.company.Id, "line": charge[7090]}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	foreign := read("")
	if c := foreign.AccountCurrency; c == nil || c.LedgerBalanceCents != -4000 || c.ClearedBalanceCents != -4000 || foreign.LedgerBalanceCents != -3000 {
		t.Fatalf("foreign card register = %+v", foreign.AccountCurrency)
	}
}

func TestWebRegisterForeignAmountsAndUnsettledVoids(t *testing.T) {
	p := newPagesEnv(t)
	_, first := p.postEntry(t, "2026-05-01", 7001, 7008, 10000, "Foreign deposit")
	_, second := p.postEntry(t, "2026-05-02", 7003, 7001, 2000, "Legacy statement withdrawal")
	void, third := p.postEntry(t, "2026-05-03", 7003, 7001, 1800, "Voided")
	reversal, fourth := p.postEntry(t, "2026-05-04", 7001, 7003, 1800, "Reversed")
	_, last := p.postEntry(t, "2026-05-05", 7001, 7008, 3500, "Foreign deposit two")
	params := dbx.Params{
		"company": p.company.Id, "first": first[7001], "second": second[7001],
		"third": third[7001], "fourth": fourth[7001], "last": last[7001],
		"void": void, "reversal": reversal,
	}
	for _, query := range []string{
		"UPDATE accounts SET currency_code = 'EUR' WHERE company = {:company} AND public_id = 7001",
		"UPDATE journal_lines SET currency_code = 'EUR', foreign_debit_cents = 8000, cleared_at = '2026-05-01' WHERE company = {:company} AND public_id = {:first}",
		"UPDATE journal_lines SET currency_code = 'EUR', foreign_debit_cents = 2200 WHERE company = {:company} AND public_id = {:last}",
		"UPDATE journal_entries SET source_kind = 'bank_statement_import' WHERE company = {:company} AND id = (SELECT journal_entry FROM journal_lines WHERE company = {:company} AND public_id = {:second})",
		"UPDATE journal_entries SET voided_at = '2026-05-04', reversed_by_entry = (SELECT id FROM journal_entries WHERE company = {:company} AND public_id = {:reversal}) WHERE company = {:company} AND public_id = {:void}",
	} {
		if _, err := p.app.DB().NewQuery(query).Bind(params).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	_, banking := p.createStaffMember(p.company, "Banking Only", "reg-foreign@example.test", auth.RoleCustom, []string{string(auth.SectionBanking)})
	read := func(query string) ledger.AccountRegisterResult {
		t.Helper()
		_, data := p.do(t, http.MethodGet, p.base+"/accounts/7001/register"+query, "", banking, http.StatusOK)
		return decodeJSON[ledger.AccountRegisterResult](t, data)
	}
	register := read("?from=2026-05-02&to=2026-05-04")
	if currency := register.AccountCurrency; currency == nil || currency.Code != "EUR" || currency.HomeCode == "EUR" ||
		currency.OpeningBalanceCents != 8000 || currency.ClosingBalanceCents != 6000 ||
		currency.LedgerBalanceCents != 8200 || currency.ClearedBalanceCents != 8000 || register.LedgerBalanceCents != 11500 {
		t.Fatalf("currency = %+v, home balance = %d", currency, register.LedgerBalanceCents)
	}
	if len(register.Entries) != 3 {
		t.Fatalf("expected three register lines, got %+v", register.Entries)
	}
	for i, want := range []struct {
		signed  ledger.Cents
		missing bool
		void    bool
	}{{-2000, false, false}, {0, true, true}, {0, true, true}} {
		row := register.Entries[i]
		if amount := row.AccountAmounts; amount == nil || amount.SignedCents != want.signed || amount.Missing != want.missing ||
			amount.RunningBalanceCents != 6000 || row.UnsettledVoid != want.void {
			t.Fatalf("row %d = %+v, amount %+v", i, row, amount)
		}
	}
	filtered := read("?from=2026-05-02&source=manual")
	if len(filtered.Entries) != 3 || filtered.Entries[2].AccountAmounts.RunningBalanceCents != 8200 {
		t.Fatalf("source filter changed running balance: %+v", filtered)
	}
	if _, err := p.app.DB().NewQuery("UPDATE journal_lines SET cleared_at = '2026-05-05' WHERE company = {:company} AND public_id = {:fourth}").Bind(params).Execute(); err != nil {
		t.Fatal(err)
	}
	settled := read("?from=2026-05-03&to=2026-05-04")
	if len(settled.Entries) != 2 || settled.Entries[0].UnsettledVoid || settled.Entries[1].UnsettledVoid || !settled.Entries[1].Cleared {
		t.Fatalf("settled pair = %+v", settled.Entries)
	}
	p.do(t, http.MethodGet, p.base+"/accounts/7008/register", "", banking, http.StatusNotFound)

	// A memo in some other currency moves nothing and is flagged, a revaluation
	// and its reversal move nothing by design, and a draft is not there at all.
	setCurrency := func(code string) {
		t.Helper()
		if _, err := p.app.DB().NewQuery("UPDATE accounts SET currency_code = {:code} WHERE company = {:company} AND public_id = 7001").
			Bind(dbx.Params{"code": code, "company": p.company.Id}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	setCurrency("")
	_, other := p.postEntry(t, "2026-05-06", 7001, 7008, 900, "Other currency")
	reval, _ := p.postEntry(t, "2026-05-07", 7001, 7008, 100, "Revaluation")
	back, _ := p.postEntry(t, "2026-05-08", 7008, 7001, 100, "Revaluation reversed")
	draft, draftLines := p.postEntry(t, "2026-05-09", 7001, 7008, 700, "Draft")
	setCurrency("EUR")
	for _, query := range []string{
		"UPDATE journal_lines SET currency_code = 'GBP', foreign_debit_cents = 600 WHERE company = {:company} AND public_id = {:other}",
		"UPDATE journal_entries SET source_kind = 'currency_revaluation' WHERE company = {:company} AND public_id = {:reval}",
		"UPDATE journal_entries SET reverses_entry = (SELECT id FROM journal_entries WHERE company = {:company} AND public_id = {:reval}) WHERE company = {:company} AND public_id = {:back}",
		"UPDATE journal_lines SET currency_code = 'EUR', foreign_debit_cents = 650 WHERE company = {:company} AND public_id = {:draftLine}",
		"UPDATE journal_entries SET is_posted = false WHERE company = {:company} AND public_id = {:draft}",
	} {
		if _, err := p.app.DB().NewQuery(query).Bind(dbx.Params{"company": p.company.Id, "other": other[7001], "reval": reval, "back": back, "draft": draft, "draftLine": draftLines[7001]}).Execute(); err != nil {
			t.Fatal(err)
		}
	}
	late := read("?from=2026-05-06")
	if len(late.Entries) != 3 || late.AccountCurrency.LedgerBalanceCents != 8200 {
		t.Fatalf("late register = %+v, %+v", late.AccountCurrency, late.Entries)
	}
	for i, missing := range []bool{true, false, false} {
		if amount := late.Entries[i].AccountAmounts; amount.SignedCents != 0 || amount.Missing != missing {
			t.Errorf("late row %d = %+v, want missing %v", i, amount, missing)
		}
	}
}
