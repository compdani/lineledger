package postingtest

import (
	"fmt"
	"net/http"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/editlock"
	"github.com/compdani/lineledger/internal/ledger"
)

func (e *parityEnv) createExpense(t *testing.T, reference, date string, cents ledger.Cents, taxCodeID int64) ledger.ExpenseResult {
	t.Helper()
	tax := ""
	if taxCodeID != 0 {
		tax = fmt.Sprintf(`,"tax_code_id":%d`, taxCodeID)
	}
	var out ledger.ExpenseResult
	e.json(http.MethodPost, e.base("parity-co")+"/expenses", fmt.Sprintf(`{
		"payment_account_id":1000,"expense_date":%q,"reference":%q,"payee_name":"Office Store","memo":"Expense",
		"lines":[{"account_id":5000,"description":"Supplies","amount_cents":%d%s}]
	}`, date, reference, cents, tax), e.vendorsTok, http.StatusCreated, &out)
	return out
}

func TestParityRowsExpenses(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/expenses"

	t.Run("web.expenses.create", func(t *testing.T) {
		e.t = t
		created := e.createExpense(t, "EXP-1", "2026-10-01", 4000, 301)
		if created.Status != "draft" || created.AmountCents != 4200 || created.Reference != "EXP-1" || len(created.Lines) != 1 {
			t.Fatalf("expense = %+v", created)
		}
		if created.Lines[0].TaxCents != 200 {
			t.Fatalf("expense tax = %+v", created.Lines[0])
		}
		e.do(http.MethodPost, base, `{"payment_account_id":4000,"expense_date":"2026-10-01","payee_name":"X",
			"lines":[{"account_id":5000,"amount_cents":100}]}`, e.vendorsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"payment_account_id":1000,"expense_date":"2026-10-01","payee_name":"X",
			"lines":[{"account_id":6001,"amount_cents":100}]}`, e.vendorsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"payment_account_id":1000,"expense_date":"2026-10-01","payee_name":"X","lines":[]}`,
			e.vendorsTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"payment_account_id":1000,"expense_date":"2026-10-01","payee_name":"X",
			"lines":[{"account_id":5000,"amount_cents":100}]}`, e.bankingTok, http.StatusForbidden)
		e.do(http.MethodGet, base, "", e.bankingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/expenses", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.expenses.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 3; i++ {
			e.createExpense(t, fmt.Sprintf("EXP-IDX-%d", i), fmt.Sprintf("2026-10-%02d", 3-i), ledger.Cents(1000+i), 0)
		}
		method := e.record("payment_methods", map[string]any{
			"public_id": 901, "company": e.company.Id, "name": "Company card", "is_active": true,
		})
		e.json(http.MethodPost, base, fmt.Sprintf(`{"payment_account_id":1000,"payment_method_id":%d,
			"expense_date":"2026-10-04","reference":"EXP-METHOD","payee_name":"Card Cafe","memo":"Lunch",
			"lines":[{"account_id":5000,"amount_cents":500}]}`, method.GetInt64("public_id")), e.vendorsTok, http.StatusCreated, nil)
		var list struct {
			Items []ledger.ExpenseResult `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?search=EXP-IDX-", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 3 || list.Meta.PerPage != 25 || len(list.Items) != 3 {
			t.Fatalf("expense search = %+v", list)
		}
		// Dates run opposite to ids, so a public-id order cannot pass.
		if list.Items[0].Reference != "EXP-IDX-0" || list.Items[1].Reference != "EXP-IDX-1" ||
			list.Items[2].Reference != "EXP-IDX-2" {
			t.Fatalf("expense order = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?search=EXP-IDX-1", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 1 || len(list.Items) != 1 || list.Items[0].AmountCents != 1001 {
			t.Fatalf("expense number search = %+v", list.Items)
		}
		// Search also reaches the payee name.
		e.json(http.MethodGet, base+"?search=Card+Cafe", "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 1 || list.Items[0].Reference != "EXP-METHOD" {
			t.Fatalf("expense payee search = %+v", list.Items)
		}
		// Payment-method filter.
		e.json(http.MethodGet, base+fmt.Sprintf("?payment_method_id=%d", method.GetInt64("public_id")), "", e.vendorsTok, http.StatusOK, &list)
		if list.Meta.Total != 1 || list.Items[0].Reference != "EXP-METHOD" {
			t.Fatalf("expense method filter = %+v", list.Items)
		}
		// Page windows and a page past the end.
		e.json(http.MethodGet, base+"?search=EXP-IDX-&per_page=1&page=2", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].Reference != "EXP-IDX-1" || list.Meta.Page != 2 || list.Meta.TotalPages != 3 {
			t.Fatalf("expense page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?search=EXP-IDX-&per_page=1&page=99", "", e.vendorsTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total != 3 {
			t.Fatalf("expense page past end = %+v", list)
		}
		e.do(http.MethodGet, base, "", e.bankingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/expenses", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.expenses.edit", func(t *testing.T) {
		e.t = t
		created := e.createExpense(t, "EXP-EDIT", "2026-10-02", 2000, 0)
		var updated ledger.ExpenseResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"payment_account_id":1000,
			"expense_date":"2026-10-02","reference":"EXP-EDIT","payee_name":"Office Store","memo":"Changed",
			"lines":[{"account_id":5000,"description":"Changed","amount_cents":2500}]}`, e.vendorsTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.AmountCents != 2500 {
			t.Fatalf("updated expense = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/expenses/%d", created.ID), `{"payment_account_id":6001,
			"expense_date":"2026-10-02","lines":[{"account_id":6001,"amount_cents":1}]}`, e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"payment_account_id":1000,
			"expense_date":"2026-10-02","lines":[{"account_id":5000,"amount_cents":1}]}`, e.bankingTok, http.StatusForbidden)
	})

	t.Run("web.expenses.show", func(t *testing.T) {
		e.t = t
		created := e.createExpense(t, "EXP-SHOW", "2026-10-03", 8000, 301)
		var detail ledger.ExpenseResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusOK, &detail)
		if detail.AmountCents != 8400 || detail.Status != "draft" || len(detail.Lines) != 1 || detail.Lines[0].TaxCents != 400 {
			t.Fatalf("expense detail = %+v", detail)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "{}", e.vendorsTok, http.StatusOK)
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusOK, &detail)
		if detail.Status != "posted" || detail.JournalEntryID == nil {
			t.Fatalf("posted expense = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/expenses/%d", created.ID), "", e.ownerTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusForbidden)
	})
}

func (e *parityEnv) lease(collection, recordID, userID string) (string, string) {
	e.t.Helper()
	lock, err := editlock.New(nil, nil).Acquire(e.app, userID, e.company.Id, collection, recordID, false)
	if err != nil || !lock.Acquired {
		e.t.Fatalf("acquire lease: %+v %v", lock, err)
	}
	return lock.Token, lock.Version
}

func TestParityRowsReimbursements(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/reimbursements"
	create := func(number, date string, cents ledger.Cents) ledger.BillResult {
		t.Helper()
		var out ledger.BillResult
		e.json(http.MethodPost, base, fmt.Sprintf(`{"contact_id":6003,"bill_type":"employee_reimbursement","bill_no":%q,
			"bill_date":%q,"due_date":%q,"memo":"Travel",
			"lines":[{"account_id":5000,"description":"Mileage","quantity":"1","unit_price_cents":%d}]}`,
			number, date, date, cents), e.employeesTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.reimbursements.create", func(t *testing.T) {
		e.t = t
		created := create("REIM-1", "2026-10-01", 10000)
		if created.BillType != "employee_reimbursement" || created.TotalCents != 10000 || created.Status != "draft" {
			t.Fatalf("reimbursement = %+v", created)
		}
		e.do(http.MethodPost, base, `{"contact_id":6001,"bill_type":"employee_reimbursement","bill_no":"REIM-2",
			"bill_date":"2026-10-01","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`,
			e.employeesTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6101,"bill_type":"employee_reimbursement","bill_no":"REIM-3",
			"bill_date":"2026-10-01","lines":[{"account_id":5000,"quantity":"1","unit_price_cents":100}]}`,
			e.employeesTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"contact_id":6003,"bill_type":"employee_reimbursement","bill_no":"REIM-4",
			"bill_date":"2026-10-01","lines":[{"account_id":6001,"quantity":"1","unit_price_cents":100}]}`,
			e.employeesTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/reimbursements", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.reimbursements.index", func(t *testing.T) {
		e.t = t
		create("REIM-IDX-0", "2026-10-01", 1000)
		create("REIM-IDX-1", "2026-10-03", 1001)
		create("REIM-IDX-2", "2026-10-02", 1002)
		// The memo is not one of Laravel's reimbursement search columns.
		var memo ledger.BillResult
		e.json(http.MethodPost, base, `{"contact_id":6003,"bill_type":"employee_reimbursement","bill_no":"REIM-MEMO",
			"bill_date":"2026-10-04","memo":"NEEDLE-MEMO",
			"lines":[{"account_id":5000,"description":"Mileage","quantity":"1","unit_price_cents":1003}]}`,
			e.employeesTok, http.StatusCreated, &memo)
		var page struct {
			Items []ledger.BillResult `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?q=REIM-IDX-&status=draft", "", e.employeesTok, http.StatusOK, &page)
		if page.Meta.Total != 3 || page.Meta.PerPage != 25 || len(page.Items) != 3 {
			t.Fatalf("reimbursement list = %+v", page)
		}
		if page.Items[0].BillNo != "REIM-IDX-1" || page.Items[2].BillNo != "REIM-IDX-0" {
			t.Fatalf("reimbursement order = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=REIM-IDX-1", "", e.employeesTok, http.StatusOK, &page)
		if page.Meta.Total != 1 || page.Items[0].BillNo != "REIM-IDX-1" {
			t.Fatalf("reimbursement search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?q=Pat+Employee", "", e.employeesTok, http.StatusOK, &page)
		if page.Meta.Total < 4 {
			t.Fatalf("reimbursement payee search = %+v", page.Meta)
		}
		e.json(http.MethodGet, base+"?q=NEEDLE-MEMO", "", e.employeesTok, http.StatusOK, &page)
		if page.Meta.Total != 0 {
			t.Fatalf("reimbursement memo search = %+v", page.Items)
		}
		e.json(http.MethodGet, base+"?status=posted", "", e.employeesTok, http.StatusOK, &page)
		if page.Meta.Total != 0 {
			t.Fatalf("reimbursement status filter = %+v", page.Meta)
		}
		e.json(http.MethodGet, base+"?q=REIM-IDX-&per_page=1&page=2", "", e.employeesTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].BillNo != "REIM-IDX-2" || page.Meta.Page != 2 || page.Meta.TotalPages != 3 {
			t.Fatalf("reimbursement page 2 = %+v", page)
		}
		e.json(http.MethodGet, base+"?q=REIM-IDX-&per_page=1&page=99", "", e.employeesTok, http.StatusOK, &page)
		if len(page.Items) != 0 || page.Meta.Total != 3 {
			t.Fatalf("reimbursement page past end = %+v", page)
		}
		e.do(http.MethodGet, base, "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/reimbursements", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.reimbursements.edit", func(t *testing.T) {
		e.t = t
		created := create("REIM-EDIT", "2026-10-02", 2000)
		record, err := e.app.FindFirstRecordByFilter(ledger.CollectionBills,
			"company = {:company} && public_id = {:id}", dbx.Params{"company": e.company.Id, "id": created.ID})
		if err != nil {
			t.Fatal(err)
		}
		token, version := e.lease(editlock.ResourceBills, record.Id, e.owner.Id)
		req := newJSONRequest(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6003,
			"bill_type":"employee_reimbursement","bill_no":"REIM-EDIT","bill_date":"2026-10-02","memo":"Changed",
			"lines":[{"account_id":5000,"description":"Changed","quantity":"1","unit_price_cents":2500}]}`)
		req.Header.Set("Authorization", "Bearer "+e.employeesTok)
		req.Header.Set("X-Edit-Lock-Token", token)
		req.Header.Set("X-Edit-Lock-Version", version)
		rec := serveJSON(e, req, http.StatusOK)
		var updated ledger.BillResult
		decodeInto(t, rec.Body.Bytes(), &updated)
		if updated.Memo != "Changed" || updated.TotalCents != 2500 {
			t.Fatalf("updated reimbursement = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/reimbursements/%d", created.ID), `{"contact_id":6101,
			"bill_type":"employee_reimbursement","bill_no":"REIM-EDIT","bill_date":"2026-10-02",
			"lines":[{"account_id":6001,"quantity":"1","unit_price_cents":1}]}`, e.ownerTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"contact_id":6003,
			"bill_type":"employee_reimbursement","bill_no":"REIM-EDIT","bill_date":"2026-10-02",
			"lines":[{"account_id":5000,"quantity":"1","unit_price_cents":1}]}`, e.vendorsTok, http.StatusForbidden)
	})

	t.Run("web.reimbursements.show", func(t *testing.T) {
		e.t = t
		created := create("REIM-SHOW", "2026-10-03", 5000)
		var detail ledger.BillResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.employeesTok, http.StatusOK, &detail)
		if detail.TotalCents != 5000 || detail.Status != "draft" || detail.BillType != "employee_reimbursement" {
			t.Fatalf("reimbursement detail = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/reimbursements/%d", created.ID), "", e.ownerTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.vendorsTok, http.StatusForbidden)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d/print", base, created.ID), "", e.employeesTok, http.StatusOK)
	})
}
