package postingtest

import (
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/ledger"
)

type parityPage struct {
	Items []ledger.InvoiceResult `json:"items"`
	Meta  struct {
		Page       int `json:"page"`
		PerPage    int `json:"per_page"`
		Total      int `json:"total"`
		TotalPages int `json:"total_pages"`
	} `json:"meta"`
}

func (e *parityEnv) createInvoice(t *testing.T, number, date string, accountID int64, cents ledger.Cents, taxCodeID int64) ledger.InvoiceResult {
	t.Helper()
	tax := ""
	if taxCodeID != 0 {
		tax = fmt.Sprintf(`, "tax_code_id": %d`, taxCodeID)
	}
	var out ledger.InvoiceResult
	e.json(http.MethodPost, e.base("parity-co")+"/invoices", fmt.Sprintf(`{
		"contact_id": 6001, "invoice_no": %q, "invoice_date": %q, "due_date": %q,
		"lines": [{"account_id": %d, "description": "Work", "quantity": "1", "unit_price_cents": %d%s}]
	}`, number, date, date, accountID, cents, tax), e.ownerTok, http.StatusCreated, &out)
	return out
}

func TestParityRowsInvoices(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/invoices"

	t.Run("web.invoices.create", func(t *testing.T) {
		e.t = t
		var options struct {
			Today             string `json:"today"`
			NextInvoiceNumber string `json:"next_invoice_number"`
			Customers         []struct {
				ID          int64  `json:"id"`
				DisplayName string `json:"display_name"`
			} `json:"customers"`
		}
		e.json(http.MethodGet, base+"/options", "", e.customersTok, http.StatusOK, &options)
		if options.Today == "" || options.NextInvoiceNumber != "INV-000001" || len(options.Customers) != 1 || options.Customers[0].ID != 6001 {
			t.Fatalf("invoice options = %+v", options)
		}
		// The create form saves the prefilled number, contact, dates and taxed line.
		created := e.createInvoice(t, options.NextInvoiceNumber, options.Today, 4000, 20000, 301)
		if created.Status != "draft" || created.SubtotalCents != 20000 || created.TaxCents != 1000 || created.TotalCents != 21000 {
			t.Fatalf("created invoice = %+v", created)
		}
		// A duplicate number in the company is refused.
		e.do(http.MethodPost, base, `{"contact_id":6001,"invoice_no":"INV-000001","invoice_date":"2026-01-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.ownerTok, http.StatusConflict)
		// A vendor is not a customer, and another company's customer is invisible.
		e.do(http.MethodPost, base, `{"contact_id":6002,"invoice_no":"INV-X1","invoice_date":"2026-01-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.ownerTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6101,"invoice_no":"INV-X2","invoice_date":"2026-01-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.ownerTok, http.StatusBadRequest)
		// Another company's account in the line is refused.
		e.do(http.MethodPost, base, `{"contact_id":6001,"invoice_no":"INV-X3","invoice_date":"2026-01-01",
			"lines":[{"account_id":6001,"quantity":"1","unit_price_cents":100}]}`, e.ownerTok, http.StatusBadRequest)
		// No lines is refused.
		e.do(http.MethodPost, base, `{"contact_id":6001,"invoice_no":"INV-X4","invoice_date":"2026-01-01","lines":[]}`,
			e.ownerTok, http.StatusBadRequest)
		// Vendors-only staff and the second company cannot reach the create form.
		e.do(http.MethodGet, base+"/options", "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/invoices/options", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.invoices.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 30; i++ {
			number := fmt.Sprintf("IDX-%03d", i)
			date := fmt.Sprintf("2026-05-%02d", i%28+1)
			created := e.createInvoice(t, number, date, 4000, ledger.Cents(1000+i), 0)
			if i < 7 {
				e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.ownerTok, http.StatusOK)
			}
		}
		var page parityPage
		e.json(http.MethodGet, base+"?q=IDX-", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 25 || page.Meta.Total != 30 || page.Meta.TotalPages != 2 || page.Meta.PerPage != 25 {
			t.Fatalf("page 1 = %d items, meta=%+v", len(page.Items), page.Meta)
		}
		if page.Items[0].InvoiceNo != "IDX-027" || page.Items[24].InvoiceNo != "IDX-003" {
			t.Fatalf("default order = %s ... %s", page.Items[0].InvoiceNo, page.Items[24].InvoiceNo)
		}
		e.json(http.MethodGet, base+"?q=IDX-&page=2", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 5 || page.Meta.Page != 2 || page.Items[0].InvoiceNo != "IDX-002" {
			t.Fatalf("page 2 = %d items, meta=%+v, first=%s", len(page.Items), page.Meta, page.Items[0].InvoiceNo)
		}
		e.json(http.MethodGet, base+"?q=IDX-&status=posted", "", e.customersTok, http.StatusOK, &page)
		if page.Meta.Total != 7 || len(page.Items) != 7 {
			t.Fatalf("posted filter = %d/%d", len(page.Items), page.Meta.Total)
		}
		e.json(http.MethodGet, base+"?q=IDX-029", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].InvoiceNo != "IDX-029" {
			t.Fatalf("number search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=acme&sort=invoice_no&dir=asc", "", e.customersTok, http.StatusOK, &page)
		_ = page
		if len(page.Items) != 25 || page.Items[0].InvoiceNo != "IDX-000" {
			t.Fatalf("customer search/sort = %d, first %s", len(page.Items), page.Items[0].InvoiceNo)
		}
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/invoices", "", e.ownerTok, http.StatusNotFound)
		// Another company's invoice never enters this list.
		e.json(http.MethodGet, base+"?q=OTHER-INV", "", e.ownerTok, http.StatusOK, &page)
		if len(page.Items) != 0 {
			t.Fatalf("foreign invoice leaked: %+v", page.Items)
		}
	})

	t.Run("web.invoices.edit", func(t *testing.T) {
		e.t = t
		created := e.createInvoice(t, "EDIT-1", "2026-02-01", 4000, 5000, 0)
		var updated ledger.InvoiceResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{
			"contact_id":6001,"invoice_no":"EDIT-1","invoice_date":"2026-02-02","due_date":"2026-03-01",
			"memo":"Revised","lines":[{"account_id":4000,"description":"Revised","quantity":"2","unit_price_cents":2500}]
		}`, e.customersTok, http.StatusOK, &updated)
		if updated.Updated == created.Updated || updated.Memo != "Revised" || updated.TotalCents != 5000 {
			t.Fatalf("updated invoice = %+v", updated)
		}
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"invoice_no":"EDIT-1",
			"invoice_date":"2026-02-02","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1}]}`,
			e.ownerTok, http.StatusOK)
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/invoices/%d", created.ID), `{"contact_id":6101,
			"invoice_no":"EDIT-1","invoice_date":"2026-02-02","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"invoice_no":"EDIT-1",
			"invoice_date":"2026-02-02","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1}]}`,
			e.vendorsTok, http.StatusForbidden)
		// A voided invoice cannot be edited.
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.ownerTok, http.StatusOK)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/void", base, created.ID), "", e.ownerTok, http.StatusOK)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"invoice_no":"EDIT-1",
			"invoice_date":"2026-02-02","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1}]}`,
			e.ownerTok, http.StatusConflict)
	})

	t.Run("web.invoices.show", func(t *testing.T) {
		e.t = t
		created := e.createInvoice(t, "SHOW-1", "2026-04-01", 4000, 10000, 301)
		if created.TotalCents != 10500 {
			t.Fatalf("draft total = %+v", created)
		}
		var posted ledger.InvoiceResult
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.ownerTok, http.StatusOK, &posted)
		if posted.Status != "posted" || posted.BalanceCents != 10500 || posted.JournalEntryID == 0 {
			t.Fatalf("posted = %+v", posted)
		}
		var lines []struct {
			Account int64 `db:"account"`
			Debit   int64 `db:"debit_cents"`
			Credit  int64 `db:"credit_cents"`
		}
		if err := e.app.DB().NewQuery(`
			SELECT a.public_id AS account, jl.debit_cents, jl.credit_cents
			FROM journal_lines jl
			JOIN journal_entries je ON je.id = jl.journal_entry
			JOIN accounts a ON a.id = jl.account
			WHERE je.company = {:company} AND je.public_id = {:entry}
		`).Bind(dbx.Params{"company": e.company.Id, "entry": posted.JournalEntryID}).All(&lines); err != nil {
			t.Fatal(err)
		}
		legs := map[int64][2]int64{}
		for _, line := range lines {
			legs[line.Account] = [2]int64{line.Debit, line.Credit}
		}
		if legs[1100] != [2]int64{10500, 0} || legs[4000] != [2]int64{0, 10000} || legs[2100] != [2]int64{0, 500} {
			t.Fatalf("journal legs = %+v", legs)
		}
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusOK, &posted)
		if len(posted.Lines) != 1 || posted.Lines[0].LineTaxCents != 500 || posted.Lines[0].LineTotalCents != 10500 {
			t.Fatalf("detail lines = %+v", posted.Lines)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/invoices/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusForbidden)
		// Posting twice is a conflict, not a second journal.
		var before int
		if err := e.app.DB().NewQuery("SELECT COUNT(*) FROM journal_entries WHERE company = {:company}").
			Bind(dbx.Params{"company": e.company.Id}).Row(&before); err != nil {
			t.Fatal(err)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.ownerTok, http.StatusOK)
		var after int
		if err := e.app.DB().NewQuery("SELECT COUNT(*) FROM journal_entries WHERE company = {:company}").
			Bind(dbx.Params{"company": e.company.Id}).Row(&after); err != nil {
			t.Fatal(err)
		}
		if after != before {
			t.Fatalf("journal entries = %d, want %d", after, before)
		}
	})
}

func TestParityRowsCreditMemos(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/credit-memos"
	newMemo := func(number string, cents ledger.Cents) ledger.CreditMemoResult {
		var out ledger.CreditMemoResult
		e.json(http.MethodPost, base, fmt.Sprintf(`{
			"contact_id":6001,"credit_memo_no":%q,"credit_memo_date":"2026-04-10","memo":"Return",
			"lines":[{"account_id":4000,"description":"Credit","quantity":"1","unit_price_cents":%d,"tax_code_id":301}]
		}`, number, cents), e.customersTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.credit-memos.create", func(t *testing.T) {
		e.t = t
		created := newMemo("CM-1", 4000)
		if created.Status != "draft" || created.SubtotalCents != 4000 || created.TaxCents != 200 || created.TotalCents != 4200 {
			t.Fatalf("credit memo = %+v", created)
		}
		e.do(http.MethodPost, base, `{"contact_id":6002,"credit_memo_no":"CM-2","credit_memo_date":"2026-04-10",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6001,"credit_memo_no":"CM-1","credit_memo_date":"2026-04-10",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusConflict)
		e.do(http.MethodPost, base, `{"contact_id":6101,"credit_memo_no":"CM-3","credit_memo_date":"2026-04-10",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6001,"credit_memo_no":"CM-4","credit_memo_date":"2026-04-10","lines":[]}`,
			e.customersTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.credit-memos.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 27; i++ {
			newMemo(fmt.Sprintf("CM-IDX-%03d", i), 1000)
		}
		var page struct {
			Items []ledger.CreditMemoResult `json:"items"`
			Meta  struct {
				PerPage int `json:"per_page"`
				Total   int `json:"total"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?q=IDX-", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 25 || page.Meta.Total < 27 || page.Meta.PerPage != 25 {
			t.Fatalf("credit memo page = %d/%d meta=%+v", len(page.Items), page.Meta.Total, page.Meta)
		}
		if page.Items[0].CreditMemoNo != "CM-IDX-026" {
			t.Fatalf("default order first = %s", page.Items[0].CreditMemoNo)
		}
		e.json(http.MethodGet, base+"?q=CM-IDX-004", "", e.customersTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].CreditMemoNo != "CM-IDX-004" {
			t.Fatalf("search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=CM-IDX-&status=draft", "", e.customersTok, http.StatusOK, &page)
		if page.Meta.Total != 27 {
			t.Fatalf("draft filter total = %d", page.Meta.Total)
		}
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/credit-memos", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.credit-memos.edit", func(t *testing.T) {
		e.t = t
		created := newMemo("CM-EDIT", 3000)
		var updated ledger.CreditMemoResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"credit_memo_no":"CM-EDIT",
			"credit_memo_date":"2026-04-11","memo":"Changed","lines":[{"account_id":4000,"quantity":"2","unit_price_cents":2000}]}`,
			e.customersTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.TotalCents != 4000 {
			t.Fatalf("updated = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/credit-memos/%d", created.ID), `{"contact_id":6101,
			"credit_memo_no":"CM-EDIT","credit_memo_date":"2026-04-11","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"credit_memo_no":"CM-EDIT",
			"credit_memo_date":"2026-04-11","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1}]}`,
			e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.credit-memos.show", func(t *testing.T) {
		e.t = t
		created := newMemo("CM-SHOW", 6000)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.ownerTok, http.StatusOK)
		var detail ledger.CreditMemoResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusOK, &detail)
		if detail.Status != "posted" || detail.TotalCents != 6300 || detail.JournalEntryID == 0 ||
			len(detail.Lines) != 1 || detail.Lines[0].LineTaxCents != 300 {
			t.Fatalf("credit memo detail = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/credit-memos/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusForbidden)
	})
}

func TestParityRowsCustomerReceipts(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/customer-receipts"
	invoice := e.createInvoice(t, "RCP-INV", "2026-05-01", 4000, 10000, 0)
	e.do(http.MethodPost, fmt.Sprintf("%s/invoices/%d/actions/post", e.base("parity-co"), invoice.ID), "", e.ownerTok, http.StatusOK)
	newReceipt := func(number string, cents ledger.Cents) ledger.CustomerReceiptResult {
		var out ledger.CustomerReceiptResult
		e.json(http.MethodPost, base, fmt.Sprintf(`{
			"contact_id":6001,"receipt_no":%q,"receipt_date":"2026-05-10","deposit_to_account_id":1000,
			"amount_cents":%d,"reference":"CHK-1","memo":"Payment",
			"applications":[{"invoice_id":%d,"amount_cents":%d}]
		}`, number, cents, invoice.ID, cents), e.customersTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.receipts.create", func(t *testing.T) {
		e.t = t
		var options struct {
			NextReceiptNumber string `json:"next_receipt_number"`
			DepositAccounts   []struct {
				ID int64 `json:"id"`
			} `json:"deposit_accounts"`
		}
		e.json(http.MethodGet, base+"/options", "", e.customersTok, http.StatusOK, &options)
		if options.NextReceiptNumber != "REC-000001" || len(options.DepositAccounts) != 2 {
			t.Fatalf("receipt options = %+v", options)
		}
		created := newReceipt("RCT-1", 4000)
		if created.AmountCents != 4000 || created.Status != "draft" || len(created.Applications) != 1 {
			t.Fatalf("receipt = %+v", created)
		}
		// A zero amount and a vendor are refused.
		e.do(http.MethodPost, base, `{"contact_id":6001,"receipt_no":"RCT-2","receipt_date":"2026-05-10",
			"deposit_to_account_id":1000,"amount_cents":0,"applications":[]}`, e.customersTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6002,"receipt_no":"RCT-3","receipt_date":"2026-05-10",
			"deposit_to_account_id":1000,"amount_cents":100,"applications":[]}`, e.customersTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, fmt.Sprintf(`{"contact_id":6001,"receipt_no":"RCT-4","receipt_date":"2026-05-10",
			"deposit_to_account_id":1000,"amount_cents":100,"applications":[{"invoice_id":%d,"amount_cents":100}]}`, invoice.ID+999),
			e.customersTok, http.StatusBadRequest)
		e.do(http.MethodGet, base+"/options", "", e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.receipts.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 3; i++ {
			newReceipt(fmt.Sprintf("RCT-IDX-%d", i), 100)
		}
		var list struct {
			Items []ledger.CustomerReceiptResult `json:"items"`
		}
		e.json(http.MethodGet, base+"?q=RCT-IDX-", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 3 {
			t.Fatalf("receipt list = %d", len(list.Items))
		}
		if list.Items[0].ReceiptNo != "RCT-IDX-2" || list.Items[0].ReceiptDate != "2026-05-10" {
			t.Fatalf("receipt order first = %+v", list.Items[0])
		}
		e.json(http.MethodGet, base+"?q=RCT-IDX-1", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].ReceiptNo != "RCT-IDX-1" {
			t.Fatalf("receipt search = %+v", list.Items)
		}
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/customer-receipts", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.receipts.edit", func(t *testing.T) {
		e.t = t
		created := newReceipt("RCT-EDIT", 2000)
		var updated ledger.CustomerReceiptResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), fmt.Sprintf(`{"contact_id":6001,"receipt_no":"RCT-EDIT",
			"receipt_date":"2026-05-11","deposit_to_account_id":1000,"amount_cents":2500,"reference":"CHK-9",
			"applications":[{"invoice_id":%d,"amount_cents":2500}]}`, invoice.ID), e.customersTok, http.StatusOK, &updated)
		if updated.AmountCents != 2500 || updated.Reference != "CHK-9" {
			t.Fatalf("updated receipt = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/customer-receipts/%d", created.ID), `{"contact_id":6101,
			"receipt_no":"RCT-EDIT","receipt_date":"2026-05-11","deposit_to_account_id":6001,"amount_cents":1,"applications":[]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"receipt_no":"RCT-EDIT",
			"receipt_date":"2026-05-11","deposit_to_account_id":1000,"amount_cents":1,"applications":[]}`,
			e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.receipts.show", func(t *testing.T) {
		e.t = t
		created := newReceipt("RCT-SHOW", 1500)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.ownerTok, http.StatusOK)
		var detail ledger.CustomerReceiptResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusOK, &detail)
		if detail.Status != "posted" || detail.AmountCents != 1500 || detail.JournalEntryID == 0 ||
			len(detail.Applications) != 1 || detail.Applications[0].AmountCents != 1500 {
			t.Fatalf("receipt detail = %+v", detail)
		}
		var invoiceDetail ledger.InvoiceResult
		e.json(http.MethodGet, fmt.Sprintf("%s/invoices/%d", e.base("parity-co"), invoice.ID), "", e.customersTok, http.StatusOK, &invoiceDetail)
		if invoiceDetail.AmountPaidCents != 1500 {
			t.Fatalf("invoice paid = %d", invoiceDetail.AmountPaidCents)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/customer-receipts/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusForbidden)
	})
}

func TestParityRowsEstimates(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/estimates"
	newEstimate := func(number string, cents ledger.Cents, account int64) ledger.EstimateResult {
		var out ledger.EstimateResult
		e.json(http.MethodPost, base, fmt.Sprintf(`{"contact_id":6001,"estimate_no":%q,"estimate_date":"2026-06-01",
			"expires_on":"2027-07-01","customer_po":"PO-7","memo":"Quote","customer_message":"Thanks",
			"lines":[{"account_id":%d,"description":"Service","quantity":"2","unit_price_cents":%d,"tax_code_id":301}]}`,
			number, account, cents), e.customersTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.estimates.create", func(t *testing.T) {
		e.t = t
		created := newEstimate("EST-1", 5000, 4000)
		if created.Status != ledger.EstimateStatusPending || created.SubtotalCents != 10000 || created.TaxCents != 500 || created.TotalCents != 10500 {
			t.Fatalf("estimate = %+v", created)
		}
		if created.CustomerPO != "PO-7" || len(created.Lines) != 1 || created.Lines[0].LineSubtotalCents != 10000 {
			t.Fatalf("estimate fields = %+v", created)
		}
		e.do(http.MethodPost, base, `{"contact_id":6002,"estimate_no":"EST-2","estimate_date":"2026-06-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6001,"estimate_no":"EST-1","estimate_date":"2026-06-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusConflict)
		e.do(http.MethodPost, base, `{"contact_id":6101,"estimate_no":"EST-3","estimate_date":"2026-06-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.estimates.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 3; i++ {
			newEstimate(fmt.Sprintf("EST-IDX-%d", i), 1000, 4000)
		}
		var list struct {
			Items []ledger.EstimateResult `json:"items"`
		}
		e.json(http.MethodGet, base, "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 4 {
			t.Fatalf("estimate list = %d", len(list.Items))
		}
		e.json(http.MethodGet, base+"?search=acme", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 4 {
			t.Fatalf("estimate customer search = %d", len(list.Items))
		}
		e.json(http.MethodGet, base+"?status=accepted", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 0 {
			t.Fatalf("accepted filter = %d", len(list.Items))
		}
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/estimates", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.estimates.edit", func(t *testing.T) {
		e.t = t
		created := newEstimate("EST-EDIT", 3000, 4000)
		var updated ledger.EstimateResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"estimate_no":"EST-EDIT",
			"estimate_date":"2026-06-02","memo":"Revised","lines":[{"account_id":4000,"description":"Revised","quantity":"1","unit_price_cents":4000}]}`,
			e.customersTok, http.StatusOK, &updated)
		if updated.Memo != "Revised" || updated.TotalCents != 4000 || updated.Status != ledger.EstimateStatusPending {
			t.Fatalf("updated estimate = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/estimates/%d", created.ID), `{"contact_id":6101,
			"estimate_no":"EST-EDIT","estimate_date":"2026-06-02","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		// A converted estimate is refused.
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/convert", base, created.ID), "", e.ownerTok, http.StatusOK)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"estimate_no":"EST-EDIT",
			"estimate_date":"2026-06-02","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1}]}`,
			e.customersTok, http.StatusConflict)
	})

	t.Run("web.estimates.show", func(t *testing.T) {
		e.t = t
		created := newEstimate("EST-SHOW", 2500, 4000)
		var detail ledger.EstimateResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusOK, &detail)
		if detail.TotalCents != 5250 || detail.EffectiveStatus != ledger.EstimateStatusPending || len(detail.Lines) != 1 {
			t.Fatalf("estimate detail = %+v", detail)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/accept", base, created.ID), "", e.customersTok, http.StatusOK)
		var converted ledger.InvoiceResult
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/convert", base, created.ID), "", e.customersTok, http.StatusOK, &converted)
		if converted.Status != "draft" || converted.TotalCents != 5250 {
			t.Fatalf("converted invoice = %+v", converted)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/estimates/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusForbidden)
	})
}

func TestParityRowsSalesOrders(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/sales-orders"
	newOrder := func(number string, cents ledger.Cents) ledger.SalesOrderResult {
		var out ledger.SalesOrderResult
		e.json(http.MethodPost, base, fmt.Sprintf(`{"contact_id":6001,"order_no":%q,"order_date":"2026-07-01",
			"expected_date":"2026-07-15","memo":"Order","customer_message":"Thanks",
			"lines":[{"account_id":4000,"description":"Service","quantity":"2","unit_price_cents":%d,"tax_code_id":301}]}`,
			number, cents), e.customersTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.sales-orders.create", func(t *testing.T) {
		e.t = t
		created := newOrder("SO-1", 4000)
		if created.Status != "open" || created.SubtotalCents != 8000 || created.TaxCents != 400 || created.TotalCents != 8400 ||
			len(created.Lines) != 1 {
			t.Fatalf("sales order = %+v", created)
		}
		e.do(http.MethodPost, base, `{"contact_id":6002,"order_no":"SO-2","order_date":"2026-07-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"contact_id":6001,"order_no":"SO-1","order_date":"2026-07-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusConflict)
		e.do(http.MethodPost, base, `{"contact_id":6101,"order_no":"SO-3","order_date":"2026-07-01",
			"lines":[{"account_id":4000,"quantity":"1","unit_price_cents":100}]}`, e.customersTok, http.StatusUnprocessableEntity)
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.sales-orders.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 3; i++ {
			newOrder(fmt.Sprintf("SO-IDX-%d", i), 1000)
		}
		var list struct {
			Items []ledger.SalesOrderResult `json:"items"`
		}
		e.json(http.MethodGet, base, "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 4 {
			t.Fatalf("sales order list = %d", len(list.Items))
		}
		e.json(http.MethodGet, base+"?q=SO-IDX-1", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].OrderNo != "SO-IDX-1" {
			t.Fatalf("sales order search = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?status=cancelled", "", e.customersTok, http.StatusOK, &list)
		if len(list.Items) != 0 {
			t.Fatalf("cancelled filter = %d", len(list.Items))
		}
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/sales-orders", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.sales-orders.edit", func(t *testing.T) {
		e.t = t
		created := newOrder("SO-EDIT", 3000)
		var updated ledger.SalesOrderResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"order_no":"SO-EDIT",
			"order_date":"2026-07-02","memo":"Changed","lines":[{"account_id":4000,"description":"Changed","quantity":"1","unit_price_cents":5000}]}`,
			e.customersTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.TotalCents != 5000 {
			t.Fatalf("updated order = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/sales-orders/%d", created.ID), `{"contact_id":6101,
			"order_no":"SO-EDIT","order_date":"2026-07-02","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6001,"order_no":"SO-EDIT",
			"order_date":"2026-07-02","lines":[{"account_id":4000,"quantity":"1","unit_price_cents":1}]}`,
			e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.sales-orders.show", func(t *testing.T) {
		e.t = t
		created := newOrder("SO-SHOW", 10000)
		var detail ledger.SalesOrderResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusOK, &detail)
		if detail.TotalCents != 21000 || detail.Status != "open" || len(detail.Lines) != 1 {
			t.Fatalf("sales order detail = %+v", detail)
		}
		var partial ledger.SalesOrderResult
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/fulfill", base, created.ID),
			fmt.Sprintf(`{"lines":[{"line_id":%d,"quantity":"1"}]}`, detail.Lines[0].ID), e.customersTok, http.StatusOK, &partial)
		if partial.Status != "partial" || len(partial.Lines) != 1 {
			t.Fatalf("partial order = %+v", partial)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/sales-orders/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusForbidden)
	})
}
