package postingtest

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/compdani/lineledger/internal/ledger"
)

func (e *parityEnv) createPurchaseOrder(t *testing.T, number string, quantity string, cents ledger.Cents) ledger.PurchaseOrderResult {
	t.Helper()
	var out ledger.PurchaseOrderResult
	e.json(http.MethodPost, e.base("parity-co")+"/purchase-orders", fmt.Sprintf(`{
		"contact_id":6002,"po_no":%q,"po_date":"2026-08-01","expected_date":"2026-08-20",
		"ship_to":"Dock 2","memo":"Order","vendor_message":"Thanks",
		"lines":[{"account_id":5000,"description":"Supplies","quantity":%q,"unit_price_cents":%d,"tax_code_id":301}]
	}`, number, quantity, cents), e.vendorsTok, http.StatusCreated, &out)
	return out
}

func TestParityRowsPurchaseOrders(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/purchase-orders"

	t.Run("web.purchase-orders.create", func(t *testing.T) {
		e.t = t
		created := e.createPurchaseOrder(t, "PO-1", "2", 5000)
		if created.Status != "open" || created.SubtotalCents != 10000 || created.TaxCents != 500 || created.TotalCents != 10500 ||
			created.ShipTo != "Dock 2" || len(created.Lines) != 1 {
			t.Fatalf("purchase order = %+v", created)
		}
		e.do(http.MethodPost, base, `{"contact_id":6001,"po_no":"PO-2","po_date":"2026-08-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6101,"po_no":"PO-3","po_date":"2026-08-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6002,"po_no":"PO-1","po_date":"2026-08-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusConflict)
		e.do(http.MethodPost, base, `{"contact_id":6002,"po_no":"PO-4","po_date":"2026-08-01","lines":[]}`,
			e.vendorsTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/purchase-orders", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.purchase-orders.index", func(t *testing.T) {
		e.t = t
		open := e.createPurchaseOrder(t, "PO-IDX-OPEN", "1", 1000)
		cancelled := e.createPurchaseOrder(t, "PO-IDX-CANCEL", "1", 1000)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/cancel", base, cancelled.ID), "", e.vendorsTok, http.StatusOK)
		partial := e.createPurchaseOrder(t, "PO-IDX-PART", "2", 1000)
		var bill ledger.BillResult
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/receive", base, partial.ID),
			fmt.Sprintf(`{"lines":[{"line_id":%d,"quantity":"1"}]}`, partial.Lines[0].ID), e.vendorsTok, http.StatusOK, &bill)
		closed := e.createPurchaseOrder(t, "PO-IDX-CLOSED", "1", 1000)
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/receive", base, closed.ID),
			fmt.Sprintf(`{"lines":[{"line_id":%d,"quantity":"1"}]}`, closed.Lines[0].ID), e.vendorsTok, http.StatusOK, &bill)
		e.do(http.MethodPost, base, `{"contact_id":6002,"po_no":"PO-IDX-OLD","po_date":"2026-07-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusCreated)
		var list struct {
			Items []ledger.PurchaseOrderResult `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?status=open", "", e.vendorsTok, http.StatusOK, &list)
		found := false
		for _, item := range list.Items {
			if item.ID == open.ID && item.Status == "open" {
				found = true
			}
			if item.Status != "open" {
				t.Fatalf("open filter returned %s", item.Status)
			}
		}
		if !found || list.Meta.PerPage != 25 {
			t.Fatalf("open orders = %+v", list)
		}
		e.json(http.MethodGet, base+"?status=cancelled", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].ID != cancelled.ID || list.Items[0].Status != "cancelled" {
			t.Fatalf("cancelled orders = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?status=partial", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].ID != partial.ID || list.Items[0].Status != "partial" {
			t.Fatalf("partial orders = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?status=closed", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].ID != closed.ID || list.Items[0].Status != "closed" {
			t.Fatalf("closed orders = %+v", list.Items)
		}
		// Default order is PO date then id, descending; search reaches the
		// vendor name but not the memo.
		e.json(http.MethodGet, base+"?q=PO-IDX-", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 5 || list.Items[0].ID <= list.Items[1].ID {
			t.Fatalf("purchase order order = %+v", list)
		}
		if list.Items[len(list.Items)-1].PONo != "PO-IDX-OLD" {
			t.Fatalf("purchase order date order = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?q=Paper+Vendor", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total < 5 {
			t.Fatalf("purchase order vendor search = %+v", list.Meta)
		}
		e.json(http.MethodGet, base+"?q=Order", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 0 {
			t.Fatalf("purchase order memo search = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?q=PO-IDX-&per_page=1&page=2", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Meta.Page != 2 || list.Meta.TotalPages != 5 {
			t.Fatalf("purchase order page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?q=PO-IDX-&per_page=1&page=99", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total != 5 {
			t.Fatalf("purchase order page past end = %+v", list)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		// Another company's order and its id are invisible.
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/purchase-orders/%d", open.ID), "", e.otherTok, http.StatusNotFound)
	})

	t.Run("web.purchase-orders.edit", func(t *testing.T) {
		e.t = t
		created := e.createPurchaseOrder(t, "PO-EDIT", "1", 3000)
		var updated ledger.PurchaseOrderResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6002,"po_no":"PO-EDIT",
			"po_date":"2026-08-02","memo":"Changed","lines":[{"account_id":5000,"description":"Changed","quantity":"2","unit_price_cents":2000}]}`,
			e.vendorsTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.TotalCents != 4000 {
			t.Fatalf("updated order = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/purchase-orders/%d", created.ID), `{"contact_id":6101,
			"po_no":"PO-EDIT","po_date":"2026-08-02","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6002,"po_no":"PO-EDIT",
			"po_date":"2026-08-02","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":1}]}`,
			e.customersTok, http.StatusForbidden)
		// A received order can no longer be edited.
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/receive", base, created.ID),
			fmt.Sprintf(`{"lines":[{"line_id":%d,"quantity":"2"}]}`, updated.Lines[0].ID), e.vendorsTok, http.StatusOK)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6002,"po_no":"PO-EDIT",
			"po_date":"2026-08-02","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":1}]}`,
			e.vendorsTok, http.StatusConflict)
	})

	t.Run("web.purchase-orders.show", func(t *testing.T) {
		e.t = t
		created := e.createPurchaseOrder(t, "PO-SHOW", "3", 2000)
		var detail ledger.PurchaseOrderResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusOK, &detail)
		if detail.TotalCents != 6300 || detail.Status != "open" || len(detail.Lines) != 1 {
			t.Fatalf("purchase order detail = %+v", detail)
		}
		var bill ledger.BillResult
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/receive", base, created.ID),
			fmt.Sprintf(`{"lines":[{"line_id":%d,"quantity":"1"}]}`, detail.Lines[0].ID), e.vendorsTok, http.StatusOK, &bill)
		if bill.Status != "draft" || bill.TotalCents != 2100 || bill.ContactID != 6002 {
			t.Fatalf("received bill = %+v", bill)
		}
		var partial ledger.PurchaseOrderResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusOK, &partial)
		if partial.Status != "partial" {
			t.Fatalf("partial detail = %+v", partial)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/purchase-orders/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusForbidden)
	})
}

func (e *parityEnv) createVendorCredit(t *testing.T, number string, cents ledger.Cents) ledger.VendorCreditResult {
	t.Helper()
	var out ledger.VendorCreditResult
	e.json(http.MethodPost, e.base("parity-co")+"/vendor-credits", fmt.Sprintf(`{
		"contact_id":6002,"vendor_credit_no":%q,"vendor_credit_date":"2026-09-01","memo":"Credit",
		"vendor_message":"Thanks",
		"lines":[{"account_id":5000,"description":"Returned","quantity":"1","unit_price_cents":%d,"tax_code_id":301}]
	}`, number, cents), e.vendorsTok, http.StatusCreated, &out)
	return out
}

func TestParityRowsVendorCredits(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/vendor-credits"

	t.Run("web.vendor-credits.create", func(t *testing.T) {
		e.t = t
		created := e.createVendorCredit(t, "VC-1", 4000)
		if created.Status != "draft" || created.SubtotalCents != 4000 || created.TaxCents != 200 || created.TotalCents != 4200 ||
			len(created.Lines) != 1 {
			t.Fatalf("vendor credit = %+v", created)
		}
		e.do(http.MethodPost, base, `{"contact_id":6001,"vendor_credit_no":"VC-2","vendor_credit_date":"2026-09-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6101,"vendor_credit_no":"VC-3","vendor_credit_date":"2026-09-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6002,"vendor_credit_no":"VC-1","vendor_credit_date":"2026-09-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusConflict)
		e.do(http.MethodPost, base, `{"contact_id":6002,"vendor_credit_no":"VC-4","vendor_credit_date":"2026-09-01","lines":[]}`,
			e.vendorsTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
	})

	t.Run("web.vendor-credits.index", func(t *testing.T) {
		e.t = t
		second := e.createVendorCredit(t, "VC-IDX-2", 1000)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, second.ID), "", e.vendorsTok, http.StatusOK)
		voided := e.createVendorCredit(t, "VC-IDX-3", 1000)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, voided.ID), "", e.vendorsTok, http.StatusOK)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/void", base, voided.ID), "", e.vendorsTok, http.StatusOK)
		var old ledger.VendorCreditResult
		e.json(http.MethodPost, base, `{"contact_id":6002,"vendor_credit_no":"VC-IDX-OLD","vendor_credit_date":"2026-08-01",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`, e.vendorsTok, http.StatusCreated, &old)
		var list struct {
			Items []ledger.VendorCreditResult `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base, "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 4 || list.Meta.PerPage != 25 {
			t.Fatalf("vendor credits = %+v", list)
		}
		// Credit date then id, descending.
		if list.Items[0].ID != voided.ID || list.Items[1].ID != second.ID {
			t.Fatalf("vendor credit order = %+v", list.Items)
		}
		if list.Items[len(list.Items)-1].ID != old.ID {
			t.Fatalf("vendor credit date order = %+v", list.Items)
		}
		for status, want := range map[string]int64{"draft": 2, "posted": 1, "void": 1} {
			e.json(http.MethodGet, base+"?status="+status, "", e.vendorsTok, http.StatusOK, &list)
			if list.Meta.Total != want {
				t.Fatalf("vendor credit %s filter = %+v", status, list.Items)
			}
		}
		e.json(http.MethodGet, base+"?q=VC-IDX-2", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 1 || list.Items[0].ID != second.ID {
			t.Fatalf("vendor credit number search = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?q=Paper+Vendor", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 4 {
			t.Fatalf("vendor credit vendor search = %+v", list.Meta)
		}
		e.json(http.MethodGet, base+"?q=Credit", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 0 {
			t.Fatalf("vendor credit memo search = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?per_page=1&page=2", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Meta.Page != 2 || list.Meta.TotalPages != 4 {
			t.Fatalf("vendor credit page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?per_page=1&page=99", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total != 4 {
			t.Fatalf("vendor credit page past end = %+v", list)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/vendor-credits", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.vendor-credits.edit", func(t *testing.T) {
		e.t = t
		created := e.createVendorCredit(t, "VC-EDIT", 3000)
		var updated ledger.VendorCreditResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6002,"vendor_credit_no":"VC-EDIT",
			"vendor_credit_date":"2026-09-02","memo":"Changed","lines":[{"account_id":5000,"description":"Changed","quantity":"2","unit_price_cents":2000}]}`,
			e.vendorsTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.TotalCents != 4000 {
			t.Fatalf("updated credit = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/vendor-credits/%d", created.ID), `{"contact_id":6101,
			"vendor_credit_no":"VC-EDIT","vendor_credit_date":"2026-09-02","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6002,"vendor_credit_no":"VC-EDIT",
			"vendor_credit_date":"2026-09-02","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":1}]}`,
			e.customersTok, http.StatusForbidden)
		// A voided credit cannot be edited.
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.vendorsTok, http.StatusOK)
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/void", base, created.ID), "", e.vendorsTok, http.StatusOK)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6002,"vendor_credit_no":"VC-EDIT",
			"vendor_credit_date":"2026-09-02","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":1}]}`,
			e.vendorsTok, http.StatusConflict)
	})

	t.Run("web.vendor-credits.show", func(t *testing.T) {
		e.t = t
		created := e.createVendorCredit(t, "VC-SHOW", 6000)
		var posted ledger.VendorCreditResult
		e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.vendorsTok, http.StatusOK, &posted)
		if posted.Status != "posted" || posted.TotalCents != 6300 || posted.JournalEntryID == 0 {
			t.Fatalf("posted credit = %+v", posted)
		}
		var detail ledger.VendorCreditResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusOK, &detail)
		if detail.Status != "posted" || len(detail.Lines) != 1 || detail.Lines[0].LineTaxCents != 300 {
			t.Fatalf("credit detail = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/vendor-credits/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusForbidden)
	})
}

func TestParityRowsBillsIndex(t *testing.T) {
	t.Run("web.bills.index", func(t *testing.T) {
		e := newParityEnv(t)
		base := e.base("parity-co") + "/bills"
		create := func(number, date string, cents ledger.Cents, post bool) ledger.BillResult {
			t.Helper()
			var out ledger.BillResult
			e.json(http.MethodPost, base, fmt.Sprintf(`{"contact_id":6002,"bill_no":%q,"bill_date":%q,"due_date":%q,
			"lines":[{"account_id":5000,"description":"Supplies","quantity":"1","unit_price_cents":%d}]}`,
				number, date, date, cents), e.vendorsTok, http.StatusCreated, &out)
			if post {
				e.json(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, out.ID), "", e.vendorsTok, http.StatusOK, &out)
			}
			return out
		}
		for i := 0; i < 30; i++ {
			create(fmt.Sprintf("BILL-IDX-%03d", i), fmt.Sprintf("2026-05-%02d", i%28+1), ledger.Cents(1000+i), i < 7)
		}
		var page struct {
			Items []ledger.BillResult `json:"items"`
			Meta  struct {
				Page    int `json:"page"`
				PerPage int `json:"per_page"`
				Total   int `json:"total"`
			} `json:"meta"`
		}
		_ = page
		e.json(http.MethodGet, base+"?q=BILL-IDX-", "", e.vendorsTok, http.StatusOK, &page)
		if len(page.Items) != 25 || page.Meta.Total != 30 || page.Meta.PerPage != 25 {
			t.Fatalf("bill page = %d/%d meta=%+v", len(page.Items), page.Meta.Total, page.Meta)
		}
		if page.Items[0].BillNo != "BILL-IDX-027" || page.Items[24].BillNo != "BILL-IDX-003" {
			t.Fatalf("default order = %s ... %s", page.Items[0].BillNo, page.Items[24].BillNo)
		}
		e.json(http.MethodGet, base+"?q=BILL-IDX-&page=2", "", e.vendorsTok, http.StatusOK, &page)
		if len(page.Items) != 5 || page.Meta.Page != 2 {
			t.Fatalf("bill page 2 = %d meta=%+v", len(page.Items), page.Meta)
		}
		e.json(http.MethodGet, base+"?q=BILL-IDX-&status=posted", "", e.vendorsTok, http.StatusOK, &page)
		if page.Meta.Total != 7 {
			t.Fatalf("posted bills = %d", page.Meta.Total)
		}
		e.json(http.MethodGet, base+"?q=BILL-IDX-029", "", e.vendorsTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].BillNo != "BILL-IDX-029" {
			t.Fatalf("bill search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=paper&sort=bill_no&dir=asc", "", e.vendorsTok, http.StatusOK, &page)
		if len(page.Items) == 0 || page.Items[0].BillNo != "BILL-IDX-000" {
			t.Fatalf("vendor search/sort = %+v", page.Items)
		}
		// The list projection carries the Vendor column's name.
		var columns struct {
			Items []map[string]any `json:"items"`
		}
		e.json(http.MethodGet, base+"?q=BILL-IDX-000", "", e.vendorsTok, http.StatusOK, &columns)
		if len(columns.Items) != 1 || columns.Items[0]["contact_name"] != "Paper Vendor" {
			t.Fatalf("bill vendor column = %+v", columns.Items)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/bills", "", e.ownerTok, http.StatusNotFound)
		// Reimbursement bills are not part of the vendor bills list.
		var list struct {
			Items []ledger.BillResult `json:"items"`
		}
		e.json(http.MethodGet, base+"?q=BILL-IDX-", "", e.vendorsTok, http.StatusOK, &list)
		for _, item := range list.Items {
			if item.BillType != "" && item.BillType != "vendor" {
				t.Fatalf("reimbursement bill leaked: %+v", item)
			}
		}

	})
}
