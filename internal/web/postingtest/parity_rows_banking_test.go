package postingtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

func (e *parityEnv) uploadStatement(method, path, filename, content, options string, want int) *httptest.ResponseRecorder {
	e.t.Helper()
	var body bytes.Buffer
	multi := multipart.NewWriter(&body)
	part, err := multi.CreateFormFile("file", filename)
	if err != nil {
		e.t.Fatal(err)
	}
	if _, err := io.WriteString(part, content); err != nil {
		e.t.Fatal(err)
	}
	if err := multi.WriteField("options", options); err != nil {
		e.t.Fatal(err)
	}
	if err := multi.Close(); err != nil {
		e.t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, &body)
	req.Header.Set("Content-Type", multi.FormDataContentType())
	req.Header.Set("Authorization", "Bearer "+e.ownerTok)
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	if rec.Code != want {
		e.t.Fatalf("%s %s: status=%d want %d; body=%s", method, path, rec.Code, want, rec.Body.String())
	}
	return rec
}

func (e *parityEnv) createCheque(t *testing.T, number, date string, cents ledger.Cents) ledger.ChequeResult {
	t.Helper()
	var out struct {
		ID          int64  `json:"id"`
		ChequeNo    string `json:"cheque_no"`
		ChequeDate  string `json:"cheque_date"`
		PayeeName   string `json:"payee_name"`
		AmountCents int64  `json:"amount_cents"`
		Status      string `json:"status"`
		Memo        string `json:"memo"`
		Lines       []struct {
			AccountID   int64 `json:"account_id"`
			AmountCents int64 `json:"amount_cents"`
		} `json:"lines"`
	}
	e.json(http.MethodPost, e.base("parity-co")+"/cheques", fmt.Sprintf(`{
		"bank_account_id":1000,"cheque_no":%q,"cheque_date":%q,"payee_name":"Paper Vendor","memo":"Utilities",
		"lines":[{"account_id":5000,"description":"Power","amount_cents":%d}]
	}`, number, date, cents), e.bankingTok, http.StatusCreated, &out)
	return ledger.ChequeResult{
		ID: out.ID, ChequeNo: out.ChequeNo, ChequeDate: out.ChequeDate, PayeeName: out.PayeeName,
		AmountCents: ledger.Cents(out.AmountCents), Status: out.Status, Memo: out.Memo,
	}
}

func TestParityRowsCheques(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/cheques"

	t.Run("web.cheques.create", func(t *testing.T) {
		e.t = t
		created := e.createCheque(t, "CHQ-1", "2026-10-01", 12500)
		if created.Status != "draft" || created.AmountCents != 12500 || created.ChequeNo != "CHQ-1" {
			t.Fatalf("cheque = %+v", created)
		}
		// The bank account must be a bank subtype and the expense account must
		// belong to this company.
		e.do(http.MethodPost, base, `{"bank_account_id":5000,"cheque_no":"CHQ-2","cheque_date":"2026-10-01",
			"payee_name":"X","lines":[{"account_id":5000,"amount_cents":100}]}`, e.bankingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"cheque_no":"CHQ-3","cheque_date":"2026-10-01",
			"payee_name":"X","lines":[{"account_id":6001,"amount_cents":100}]}`, e.bankingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"cheque_no":"CHQ-4","cheque_date":"2026-10-01",
			"payee_name":"X","lines":[]}`, e.bankingTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/cheques", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.cheques.form", func(t *testing.T) {
		p := newParityEnv(t)
		p.t = t
		bank := p.account(1020, "1025", "Payroll Chequing", "asset", "bank", "debit")
		createOn := func(number string) int64 {
			t.Helper()
			var out struct {
				ID int64 `json:"id"`
			}
			p.json(http.MethodPost, base, fmt.Sprintf(`{
				"bank_account_id":1020,"cheque_no":%q,"cheque_date":"2026-10-10","payee_name":"Paper Vendor",
				"lines":[{"account_id":5000,"description":"Supplies","amount_cents":100}]
			}`, number), p.bankingTok, http.StatusCreated, &out)
			return out.ID
		}
		createOn("1001")
		createOn("1002")
		run := p.record("pay_runs", map[string]any{
			"public_id": 9200, "company": p.company.Id, "pay_run_no": "RUN-CHEQUE-NO", "pay_frequency": "monthly",
			"period_start": "2026-09-01", "period_end": "2026-09-30", "pay_date": "2026-09-30",
			"status": "posted", "gross_cents": 1000, "net_cents": 1000,
		})
		item := p.record("pay_run_items", map[string]any{
			"public_id": 9201, "company": p.company.Id, "pay_run": run.Id, "contact": p.employee.Id,
		})
		p.record("payroll_cheques", map[string]any{
			"public_id": 9202, "company": p.company.Id, "pay_run": run.Id, "pay_run_item": item.Id,
			"payee_contact": p.employee.Id, "bank_account": bank.Id, "cheque_no": "1003",
			"cheque_date": "2026-09-30", "payee_name": "Pat Employee", "status": "posted", "amount_cents": 1000,
		})

		number := func(query string) (next string, duplicate bool) {
			t.Helper()
			var out struct {
				Next      string `json:"next_cheque_no"`
				Duplicate bool   `json:"duplicate"`
			}
			p.json(http.MethodGet, base+"/number?"+query, "", p.bankingTok, http.StatusOK, &out)
			return out.Next, out.Duplicate
		}
		// The suggestion continues the latest number and steps past payroll
		// cheques on the same chequebook.
		if next, _ := number("bank_account_id=1020&suggest=1&number="); next != "1004" {
			t.Fatalf("suggested cheque number = %q, want 1004", next)
		}
		if _, duplicate := number("bank_account_id=1020&number=1002"); !duplicate {
			t.Fatal("used cheque number not detected")
		}
		if _, duplicate := number("bank_account_id=1020&number=1003"); !duplicate {
			t.Fatal("payroll cheque number not detected")
		}
		if _, duplicate := number("bank_account_id=1020&number=9999"); duplicate {
			t.Fatal("unused cheque number flagged")
		}
		if _, duplicate := number("bank_account_id=1010&number=1002"); duplicate {
			t.Fatal("number on another bank account flagged")
		}
		// Deleted cheques keep their number spent (Laravel SoftDeletes).
		deletedID := createOn("1004")
		p.do(http.MethodDelete, fmt.Sprintf("%s/%d", base, deletedID), "", p.bankingTok, http.StatusNoContent)
		if _, duplicate := number("bank_account_id=1020&number=1004"); !duplicate {
			t.Fatal("deleted cheque number not detected")
		}
		if next, _ := number("bank_account_id=1020&suggest=1&number="); next != "1005" {
			t.Fatalf("suggestion after deleting 1004 = %q, want 1005", next)
		}
		// The cheque being edited is not its own duplicate.
		editedID := createOn("1006")
		if _, duplicate := number(fmt.Sprintf("bank_account_id=1020&number=1006&cheque_id=%d", editedID)); duplicate {
			t.Fatal("the edited cheque flagged its own number")
		}
		p.do(http.MethodGet, base+"/number?bank_account_id=4000&number=1001", "", p.bankingTok, http.StatusNotFound)
		p.do(http.MethodGet, base+"/number?bank_account_id=1020&number=1001", "", p.customersTok, http.StatusForbidden)
		p.do(http.MethodGet, p.base("other-parity")+"/cheques/number?bank_account_id=1020&number=1001", "", p.bankingTok, http.StatusNotFound)
	})

	t.Run("web.cheques.index", func(t *testing.T) {
		e.t = t
		e.createCheque(t, "CHQ-IDX-1", "2026-10-01", 1000)
		e.createCheque(t, "CHQ-IDX-2", "2026-10-03", 1001)
		e.createCheque(t, "CHQ-IDX-3", "2026-10-02", 1002)
		// A hand-written cheque whose memo is not one of Laravel's search columns.
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"cheque_no":"CHQ-IDX-4","cheque_date":"2026-10-05",
			"payee_name":"Paper Vendor","memo":"NEEDLE-MEMO","lines":[{"account_id":5000,"amount_cents":1003}]}`,
			e.bankingTok, http.StatusCreated)
		run, err := e.app.FindFirstRecordByFilter("pay_runs", "company = {:company}", dbx.Params{"company": e.company.Id})
		if err != nil {
			// No pay run exists in the fixture, so make the minimum one.
			run = e.record("pay_runs", map[string]any{
				"public_id": 9001, "company": e.company.Id, "pay_run_no": "RUN-CHEQUE", "pay_frequency": "monthly",
				"period_start": "2026-09-01", "period_end": "2026-09-30", "pay_date": "2026-09-30",
				"status": "posted", "gross_cents": 1000, "net_cents": 1000,
			})
		}
		payrollChequeID := int64(9003)
		itemPublicID := int64(9002)
		makePayrollCheque := func(number, date string, cents int64, company, bank *core.Record, runRec *core.Record) {
			t.Helper()
			itemPublicID++
			contact := e.vendor
			if itemPublicID%2 == 0 {
				contact = e.employee
			}
			itemRec := e.record("pay_run_items", map[string]any{
				"public_id": itemPublicID, "company": company.Id, "pay_run": runRec.Id, "contact": contact.Id,
			})
			payrollChequeID++
			e.record("payroll_cheques", map[string]any{
				"public_id": payrollChequeID, "company": company.Id, "pay_run": runRec.Id, "pay_run_item": itemRec.Id,
				"payee_contact": e.vendor.Id, "bank_account": bank.Id,
				"cheque_no": number, "cheque_date": date, "payee_name": "Payroll Vendor",
				"status": "posted", "amount_cents": cents,
			})
		}
		makePayrollCheque("PAY-1", "2026-10-02", 2000, e.company, e.bank, run)
		makePayrollCheque("PAY-2", "2026-10-04", 2001, e.company, e.bank, run)
		otherRun := e.record("pay_runs", map[string]any{
			"public_id": 9101, "company": e.other.Id, "pay_run_no": "RUN-OTHER", "pay_frequency": "monthly",
			"period_start": "2026-09-01", "period_end": "2026-09-30", "pay_date": "2026-09-30",
			"status": "posted", "gross_cents": 1, "net_cents": 1,
		})
		otherEmployee := e.contact(6202, "Other Payroll Person", map[string]any{"is_employee": true}, e.other)
		otherItem := e.record("pay_run_items", map[string]any{
			"public_id": 9102, "company": e.other.Id, "pay_run": otherRun.Id, "contact": otherEmployee.Id,
		})
		otherBank := e.account(6201, "1050", "Other Chequing", "asset", "bank", "debit", e.other)
		e.record("payroll_cheques", map[string]any{
			"public_id": 9103, "company": e.other.Id, "pay_run": otherRun.Id, "pay_run_item": otherItem.Id,
			"payee_contact": otherEmployee.Id, "bank_account": otherBank.Id, "cheque_no": "PAY-OTHER", "cheque_date": "2026-10-04",
			"payee_name": "Other Payroll", "status": "posted", "amount_cents": 9999,
		})

		var list struct {
			Items []struct {
				ID          int64  `json:"id"`
				ChequeNo    string `json:"cheque_no"`
				ChequeDate  string `json:"cheque_date"`
				PayeeName   string `json:"payee_name"`
				AmountCents int64  `json:"amount_cents"`
				Status      string `json:"status"`
				Type        string `json:"type"`
				PayRunID    int64  `json:"pay_run_id"`
				PayRunNo    string `json:"pay_run_no"`
			} `json:"items"`
			Meta struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base, "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 7 || len(list.Items) != 7 || list.Meta.PerPage != 25 {
			t.Fatalf("cheque list = %+v", list)
		}
		// Cheque date descending, then id descending, across both types.
		wantOrder := []string{"CHQ-IDX-4", "PAY-2", "CHQ-IDX-2", "PAY-1", "CHQ-IDX-3", "CHQ-IDX-1", "CHQ-1"}
		gotOrder := make([]string, len(list.Items))
		for i, item := range list.Items {
			gotOrder[i] = item.ChequeNo
		}
		for i := range wantOrder {
			if gotOrder[i] != wantOrder[i] {
				t.Fatalf("cheque order = %v, want %v", gotOrder, wantOrder)
			}
		}
		var payrollItem, expenseItem *struct {
			ID          int64  `json:"id"`
			ChequeNo    string `json:"cheque_no"`
			ChequeDate  string `json:"cheque_date"`
			PayeeName   string `json:"payee_name"`
			AmountCents int64  `json:"amount_cents"`
			Status      string `json:"status"`
			Type        string `json:"type"`
			PayRunID    int64  `json:"pay_run_id"`
			PayRunNo    string `json:"pay_run_no"`
		}
		for i := range list.Items {
			item := &list.Items[i]
			switch item.ChequeNo {
			case "PAY-2":
				payrollItem = item
			case "CHQ-IDX-4":
				expenseItem = item
			}
		}
		if payrollItem == nil || payrollItem.Type != "payroll" || payrollItem.PayRunID == 0 || payrollItem.PayRunNo == "" {
			t.Fatalf("payroll cheque row = %+v", payrollItem)
		}
		if expenseItem == nil || expenseItem.Type != "expense" || expenseItem.PayRunID != 0 {
			t.Fatalf("expense cheque row = %+v", expenseItem)
		}
		// Search is cheque number or payee only: the memo is not a search column.
		e.json(http.MethodGet, base+"?search=NEEDLE-MEMO", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 0 {
			t.Fatalf("memo search = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?search=PAY-", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 2 {
			t.Fatalf("payroll cheque search = %+v", list.Items)
		}
		e.json(http.MethodGet, base+"?search=Payroll+Vendor", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 2 {
			t.Fatalf("payee search = %+v", list.Items)
		}
		// A status filter is not part of Laravel's cheque page; it must not hide rows.
		e.json(http.MethodGet, base+"?status=draft", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 7 {
			t.Fatalf("status filter changed the list = %+v", list.Meta)
		}
		// Page 2 and past the end.
		e.json(http.MethodGet, base+"?per_page=2&page=2", "", e.bankingTok, http.StatusOK, &list)
		if len(list.Items) != 2 || list.Meta.Page != 2 || list.Meta.TotalPages != 4 {
			t.Fatalf("cheque page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?per_page=2&page=99", "", e.bankingTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total != 7 {
			t.Fatalf("cheque page past end = %+v", list)
		}
		// Switching payroll off removes payroll cheques from the merged register.
		e.company.Set("features_payroll", false)
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
		e.json(http.MethodGet, base, "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 5 {
			t.Fatalf("payroll-off cheques = %+v", list.Meta)
		}
		e.company.Set("features_payroll", true)
		if err := e.app.Save(e.company); err != nil {
			t.Fatal(err)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/cheques", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.cheques.edit", func(t *testing.T) {
		e.t = t
		created := e.createCheque(t, "CHQ-EDIT", "2026-10-05", 2000)
		var updated ledger.ChequeResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"bank_account_id":1000,"cheque_no":"CHQ-EDIT",
			"cheque_date":"2026-10-05","payee_name":"Paper Vendor","memo":"Changed",
			"lines":[{"account_id":5000,"description":"Changed","amount_cents":2500}]}`, e.bankingTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.AmountCents != 2500 {
			t.Fatalf("updated cheque = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/cheques/%d", created.ID), `{"bank_account_id":6001,
			"cheque_no":"CHQ-EDIT","cheque_date":"2026-10-05","payee_name":"X","lines":[{"account_id":6001,"amount_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"bank_account_id":1000,"cheque_no":"CHQ-EDIT",
			"cheque_date":"2026-10-05","payee_name":"X","lines":[{"account_id":5000,"amount_cents":1}]}`,
			e.customersTok, http.StatusForbidden)
		// A posted cheque can be edited and reposted in place, as Laravel's form does.
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.bankingTok, http.StatusOK)
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"bank_account_id":1000,"cheque_no":"CHQ-EDIT",
			"cheque_date":"2026-10-05","payee_name":"Paper Vendor","lines":[{"account_id":5000,"amount_cents":1200}]}`,
			e.bankingTok, http.StatusOK, &updated)
		if updated.Status != "posted" || updated.AmountCents != 1200 {
			t.Fatalf("reposted cheque = %+v", updated)
		}
	})

	t.Run("web.cheques.show", func(t *testing.T) {
		e.t = t
		created := e.createCheque(t, "CHQ-SHOW", "2026-10-06", 8000)
		var detail ledger.ChequeResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.AmountCents != 8000 || detail.Status != "draft" || detail.ChequeNo != "CHQ-SHOW" ||
			len(detail.Lines) != 1 || detail.Lines[0].AmountCents != 8000 {
			t.Fatalf("cheque detail = %+v", detail)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.bankingTok, http.StatusOK)
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.Status != "posted" || detail.JournalEntryID == 0 {
			t.Fatalf("posted cheque = %+v", detail)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/void", base, created.ID), "", e.bankingTok, http.StatusOK)
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.Status != "voided" {
			t.Fatalf("void cheque = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/cheques/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusForbidden)
	})
}

func (e *parityEnv) createDeposit(t *testing.T, number, date string, accountID int64, cents ledger.Cents) ledger.DepositResult {
	t.Helper()
	var out ledger.DepositResult
	e.json(http.MethodPost, e.base("parity-co")+"/deposits", fmt.Sprintf(`{
		"bank_account_id":1000,"deposit_no":%q,"deposit_date":%q,"memo":"Deposit",
		"lines":[{"account_id":%d,"description":"Cash","amount_cents":%d}]
	}`, number, date, accountID, cents), e.bankingTok, http.StatusCreated, &out)
	return out
}

func TestParityRowsDeposits(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/deposits"

	t.Run("web.deposits.create", func(t *testing.T) {
		e.t = t
		created := e.createDeposit(t, "DEP-1", "2026-10-02", 4000, 15000)
		if created.Status != "draft" || created.AmountCents != 15000 || created.DepositNo != "DEP-1" {
			t.Fatalf("deposit = %+v", created)
		}
		e.do(http.MethodPost, base, `{"bank_account_id":5000,"deposit_no":"DEP-2","deposit_date":"2026-10-02",
			"lines":[{"account_id":4000,"amount_cents":100}]}`, e.bankingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"deposit_no":"DEP-1","deposit_date":"2026-10-02",
			"lines":[{"account_id":4000,"amount_cents":100}]}`, e.bankingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"deposit_no":"DEP-3","deposit_date":"2026-10-02",
			"lines":[{"account_id":6001,"amount_cents":100}]}`, e.bankingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"deposit_no":"DEP-4","deposit_date":"2026-10-02","lines":[]}`,
			e.bankingTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/deposits", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.deposits.index", func(t *testing.T) {
		e.t = t
		e.createDeposit(t, "DEP-IDX-0", "2026-10-01", 4000, 1000)
		e.createDeposit(t, "DEP-IDX-1", "2026-10-03", 4000, 1001)
		e.createDeposit(t, "DEP-IDX-2", "2026-10-02", 4000, 1002)
		e.do(http.MethodPost, base, `{"bank_account_id":1000,"deposit_no":"DEP-MEMO","deposit_date":"2026-10-05",
			"memo":"NEEDLE-MEMO","lines":[{"account_id":4000,"amount_cents":1003}]}`, e.bankingTok, http.StatusCreated)
		var list struct {
			Items []ledger.DepositResult `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				PerPage    int   `json:"per_page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?search=DEP-IDX-", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 3 || len(list.Items) != 3 || list.Meta.PerPage != 25 {
			t.Fatalf("deposit search = %+v", list)
		}
		// Date descending, then id descending.
		want := []string{"DEP-IDX-1", "DEP-IDX-2", "DEP-IDX-0"}
		for i, no := range want {
			if list.Items[i].DepositNo != no {
				t.Fatalf("deposit order = %+v", list.Items)
			}
		}
		sum := ledger.Cents(0)
		for _, item := range list.Items {
			sum += item.AmountCents
		}
		if sum != 3003 {
			t.Fatalf("deposit amounts = %d", sum)
		}
		// Memo is not a search column.
		e.json(http.MethodGet, base+"?search=NEEDLE-MEMO", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 0 {
			t.Fatalf("deposit memo search = %+v", list.Items)
		}
		// Laravel's deposit page has no status filter; the query must not hide rows.
		e.json(http.MethodGet, base+"?status=draft", "", e.bankingTok, http.StatusOK, &list)
		if list.Meta.Total != 5 {
			t.Fatalf("deposit status filter changed the list = %+v", list.Meta)
		}
		// Page windows and a page past the end.
		e.json(http.MethodGet, base+"?search=DEP-IDX-&per_page=1&page=2", "", e.bankingTok, http.StatusOK, &list)
		if len(list.Items) != 1 || list.Items[0].DepositNo != "DEP-IDX-2" || list.Meta.Page != 2 || list.Meta.TotalPages != 3 {
			t.Fatalf("deposit page 2 = %+v", list)
		}
		e.json(http.MethodGet, base+"?search=DEP-IDX-&per_page=1&page=99", "", e.bankingTok, http.StatusOK, &list)
		if len(list.Items) != 0 || list.Meta.Total != 3 {
			t.Fatalf("deposit page past end = %+v", list)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/deposits", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.deposits.edit", func(t *testing.T) {
		e.t = t
		created := e.createDeposit(t, "DEP-EDIT", "2026-10-03", 4000, 2000)
		var updated ledger.DepositResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"bank_account_id":1000,"deposit_no":"DEP-EDIT",
			"deposit_date":"2026-10-03","memo":"Changed","lines":[{"account_id":4000,"description":"Changed","amount_cents":2500}]}`,
			e.bankingTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.AmountCents != 2500 {
			t.Fatalf("updated deposit = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/deposits/%d", created.ID), `{"bank_account_id":6001,
			"deposit_no":"DEP-EDIT","deposit_date":"2026-10-03","lines":[{"account_id":6001,"amount_cents":1}]}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"bank_account_id":1000,"deposit_no":"DEP-EDIT",
			"deposit_date":"2026-10-03","lines":[{"account_id":4000,"amount_cents":1}]}`,
			e.customersTok, http.StatusForbidden)
	})

	t.Run("web.deposits.show", func(t *testing.T) {
		e.t = t
		created := e.createDeposit(t, "DEP-SHOW", "2026-10-04", 4000, 9000)
		var detail ledger.DepositResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.AmountCents != 9000 || detail.Status != "draft" || len(detail.Lines) != 1 {
			t.Fatalf("deposit detail = %+v", detail)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.bankingTok, http.StatusOK)
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.Status != "posted" || detail.JournalEntryID == 0 {
			t.Fatalf("posted deposit = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/deposits/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusForbidden)
	})
}

func TestParityRowsTransfers(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/transfers"
	create := func(number, date string, cents ledger.Cents) ledger.TransferResult {
		t.Helper()
		var out ledger.TransferResult
		e.json(http.MethodPost, base, fmt.Sprintf(`{"transfer_no":%q,"transfer_date":%q,
			"from_account_id":1000,"to_account_id":1010,"from_amount_cents":%d,"to_amount_cents":%d,"memo":"Move"}`,
			number, date, cents, cents), e.bankingTok, http.StatusCreated, &out)
		return out
	}

	t.Run("web.transfers.create", func(t *testing.T) {
		e.t = t
		created := create("TR-1", "2026-10-01", 12345)
		if created.Status != "draft" || created.FromAmountCents != 12345 || created.ToAmountCents != 12345 {
			t.Fatalf("transfer = %+v", created)
		}
		e.do(http.MethodPost, base, `{"transfer_date":"2026-10-01","from_account_id":1000,"to_account_id":1000,
			"from_amount_cents":1,"to_amount_cents":1}`, e.bankingTok, http.StatusBadRequest)
		e.do(http.MethodPost, base, `{"transfer_date":"2026-10-01","from_account_id":1000,"to_account_id":1010,
			"from_amount_cents":2,"to_amount_cents":1}`, e.bankingTok, http.StatusBadRequest)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
	})

	t.Run("web.transfers.index", func(t *testing.T) {
		e.t = t
		for i := 0; i < 3; i++ {
			create(fmt.Sprintf("TR-IDX-%d", i), fmt.Sprintf("2026-10-%02d", i+1), ledger.Cents(1000+i))
		}
		var page struct {
			Items []ledger.TransferResult `json:"items"`
			Meta  struct {
				Total   int `json:"total"`
				PerPage int `json:"per_page"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?q=TR-IDX-", "", e.bankingTok, http.StatusOK, &page)
		if len(page.Items) != 3 || page.Meta.Total != 3 {
			t.Fatalf("transfer list = %+v", page)
		}
		e.json(http.MethodGet, base+"?q=TR-IDX-1", "", e.bankingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].TransferNo != "TR-IDX-1" {
			t.Fatalf("transfer search = %+v", page.Items)
		}
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/transfers", "", e.ownerTok, http.StatusNotFound)
	})

	t.Run("web.transfers.edit", func(t *testing.T) {
		e.t = t
		created := create("TR-EDIT", "2026-10-02", 2000)
		var updated ledger.TransferResult
		e.json(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"transfer_no":"TR-EDIT","transfer_date":"2026-10-02",
			"from_account_id":1000,"to_account_id":1010,"from_amount_cents":2500,"to_amount_cents":2500,"memo":"Changed"}`,
			e.bankingTok, http.StatusOK, &updated)
		if updated.Memo != "Changed" || updated.FromAmountCents != 2500 {
			t.Fatalf("updated transfer = %+v", updated)
		}
		e.do(http.MethodPut, e.base("other-parity")+fmt.Sprintf("/transfers/%d", created.ID), `{"transfer_no":"TR-EDIT",
			"transfer_date":"2026-10-02","from_account_id":6001,"to_account_id":6001,"from_amount_cents":1,"to_amount_cents":1}`,
			e.otherTok, http.StatusNotFound)
		e.do(http.MethodPut, fmt.Sprintf("%s/%d", base, created.ID), `{"transfer_no":"TR-EDIT","transfer_date":"2026-10-02",
			"from_account_id":1000,"to_account_id":1010,"from_amount_cents":1,"to_amount_cents":1}`,
			e.customersTok, http.StatusForbidden)
	})

	t.Run("staff cross-currency transfer projection", func(t *testing.T) {
		e.t = t
		created := create("TR-CURRENCY", "2026-10-03", 50000)
		record, err := e.app.FindFirstRecordByFilter(ledger.CollectionTransfers, "public_id = {:id}", dbx.Params{"id": created.ID})
		if err != nil {
			t.Fatal(err)
		}
		record.Set("to_currency_code", "CAD")
		record.Set("to_amount_cents", 69000)
		record.Set("has_home_amount_cents", true)
		record.Set("home_amount_cents", 50000)
		if err := e.app.Save(record); err != nil {
			t.Fatal(err)
		}
		type projection struct {
			ledger.TransferResult
			FromLabel string `json:"from_account_label"`
			ToLabel   string `json:"to_account_label"`
			FromCode  string `json:"from_currency_code"`
			ToCode    string `json:"to_currency_code"`
			HomeCode  string `json:"home_currency_code"`
		}
		var detail projection
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		var list struct {
			Items []projection `json:"items"`
		}
		e.json(http.MethodGet, base+"?q=TR-CURRENCY", "", e.bankingTok, http.StatusOK, &list)
		if len(list.Items) != 1 {
			t.Fatalf("list: %+v", list)
		}
		for _, row := range []projection{detail, list.Items[0]} {
			if !strings.HasPrefix(row.FromLabel, "1000 — ") || !strings.HasPrefix(row.ToLabel, "1010 — ") ||
				row.FromCode != "USD" || row.ToCode != "CAD" || row.HomeCode != "USD" ||
				row.FromAmountCents != 50000 || row.ToAmountCents != 69000 || !row.HasHomeAmount || row.HomeAmountCents != 50000 {
				t.Fatalf("cross-currency transfer = %+v", row)
			}
		}
	})

	t.Run("web.transfers.show", func(t *testing.T) {
		e.t = t
		created := create("TR-SHOW", "2026-10-03", 7000)
		var detail ledger.TransferResult
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.FromAmountCents != 7000 || detail.ToAmountCents != 7000 || detail.Status != "draft" {
			t.Fatalf("transfer detail = %+v", detail)
		}
		e.do(http.MethodPost, fmt.Sprintf("%s/%d/actions/post", base, created.ID), "", e.bankingTok, http.StatusOK)
		e.json(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.bankingTok, http.StatusOK, &detail)
		if detail.Status != "posted" || detail.JournalEntryID == 0 {
			t.Fatalf("posted transfer = %+v", detail)
		}
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/transfers/%d", created.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", base, created.ID), "", e.customersTok, http.StatusForbidden)
	})
}

func TestParityRowsBankingImport(t *testing.T) {
	e := newParityEnv(t)
	path := e.base("parity-co") + "/bank-statement-imports"
	const source = "Booked,Label,Total,Closing\n2026-10-20,Daily sales,125.00,125.00\n2026-10-21,Supplies,-25.00,100.00\n"
	const mapping = `{"mapping":{"amountMode":"single","dateColumn":"Booked","descriptionColumns":["Label"],"amountColumn":"Total","balanceColumn":"Closing","dateFormat":"Y-m-d","decimalSeparator":"."}}`

	t.Run("web.banking.import", func(t *testing.T) {
		e.t = t
		var staged ledger.BankStatementImportResult
		rec := e.uploadStatement(http.MethodPost, path, "bank.csv", source, `{"account_id":1000}`, http.StatusCreated)
		if err := json.Unmarshal(rec.Body.Bytes(), &staged); err != nil {
			t.Fatal(err)
		}
		if staged.Status != ledger.BankStatementImportStatusNeedsMapping || staged.LineCount != 0 {
			t.Fatalf("staged = %+v", staged)
		}
		var mapped ledger.BankStatementImportResult
		rec = e.uploadStatement(http.MethodPut, fmt.Sprintf("%s/%d/mapping", path, staged.ID), "bank.csv", source, mapping, http.StatusOK)
		if err := json.Unmarshal(rec.Body.Bytes(), &mapped); err != nil {
			t.Fatal(err)
		}
		if mapped.Status != ledger.BankStatementImportStatusParsed || mapped.LineCount != 2 ||
			mapped.Lines[0].AmountCents != 12500 || mapped.Lines[1].AmountCents != -2500 {
			t.Fatalf("mapped = %+v", mapped)
		}
		// The uploaded CSV supports the XLSX path through the same mapping flow.
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", path, staged.ID), "", e.bankingTok, http.StatusOK)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", path, staged.ID), "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+fmt.Sprintf("/bank-statement-imports/%d", staged.ID), "", e.otherTok, http.StatusNotFound)
	})
}

func TestParityRowsBankingRegister(t *testing.T) {
	t.Run("web.banking.register", func(t *testing.T) {
		e := newParityEnv(t)
		post := func(date, memo string, debit, credit int64, cents ledger.Cents) {
			t.Helper()
			actor, err := e.policy.ResolvePrincipal(e.app, e.owner)
			if err != nil {
				t.Fatal(err)
			}
			_, err = e.service.V1CreateJournalEntry(t.Context(), actor, e.company.Id, ledger.V1JournalSaveInput{
				Post: true, EntryDate: date, Memo: memo,
				Lines: []ledger.V1JournalLineInput{{AccountID: debit, DebitCents: cents}, {AccountID: credit, CreditCents: cents}},
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		post("2026-10-01", "Sale", 1000, 4000, 10000)
		post("2026-10-05", "Supplies", 5000, 1000, 2500)
		post("2026-10-10", "Sale 2", 1000, 4000, 5000)
		var register struct {
			AccountID           int64 `json:"account_id"`
			OpeningBalanceCents int64 `json:"opening_balance_cents"`
			ClosingBalanceCents int64 `json:"closing_balance_cents"`
			Entries             []struct {
				EntryDate           string `json:"entry_date"`
				DebitCents          int64  `json:"debit_cents"`
				CreditCents         int64  `json:"credit_cents"`
				RunningBalanceCents int64  `json:"running_balance_cents"`
			} `json:"entries"`
		}
		e.json(http.MethodGet, e.base("parity-co")+"/accounts/1000/register", "", e.bankingTok, http.StatusOK, &register)
		if register.AccountID != 1000 || register.ClosingBalanceCents != 12500 || len(register.Entries) != 3 {
			t.Fatalf("register = %+v", register)
		}
		if register.Entries[0].RunningBalanceCents != 10000 || register.Entries[1].RunningBalanceCents != 7500 ||
			register.Entries[2].RunningBalanceCents != 12500 {
			t.Fatalf("running balances = %+v", register.Entries)
		}
		e.json(http.MethodGet, e.base("parity-co")+"/accounts/1000/register?from=2026-10-02&to=2026-10-09", "", e.bankingTok, http.StatusOK, &register)
		if register.OpeningBalanceCents != 10000 || register.ClosingBalanceCents != 7500 {
			t.Fatalf("range register = %+v", register)
		}
		e.do(http.MethodGet, e.base("parity-co")+"/accounts/9999/register", "", e.bankingTok, http.StatusNotFound)
		e.do(http.MethodGet, e.base("parity-co")+"/accounts/1000/register", "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("parity-co")+"/accounts/1000/register", "", e.accountingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/accounts/1000/register", "", e.bankingTok, http.StatusNotFound)
		e.do(http.MethodGet, e.base("other-parity")+"/accounts/6001/register", "", e.ownerTok, http.StatusNotFound)
		e.do(http.MethodGet, e.base("parity-co")+"/accounts/4000/register", "", e.bankingTok, http.StatusNotFound)
		e.do(http.MethodGet, e.base("parity-co")+"/accounts/4000/register", "", e.ownerTok, http.StatusOK)
		member, err := e.app.FindFirstRecordByFilter("company_members", "company = {:company} && user = {:user}", dbx.Params{"company": e.company.Id, "user": e.banking.Id})
		if err != nil {
			t.Fatal(err)
		}
		before := member.GetStringSlice("sections")
		member.Set("sections", []string{string(auth.SectionBanking), string(auth.SectionAccounting)})
		if err := e.app.Save(member); err != nil {
			t.Fatal(err)
		}
		e.do(http.MethodGet, e.base("parity-co")+"/accounts/4000/register", "", e.bankingTok, http.StatusOK)
		member.Set("sections", before)
		if err := e.app.Save(member); err != nil {
			t.Fatal(err)
		}
		picker := e.base("parity-co") + "/banking/register/accounts"
		var accounts struct {
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
		}
		e.json(http.MethodGet, picker, "", e.bankingTok, http.StatusOK, &accounts)
		if len(accounts.Items) != 2 || accounts.Items[0].ID != 1000 || accounts.Items[1].ID != 1010 {
			t.Fatalf("register account options = %+v", accounts.Items)
		}
		e.do(http.MethodGet, picker, "", e.accountingTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/banking/register/accounts", "", e.bankingTok, http.StatusNotFound)

	})
}

func TestParityRowsBankingRules(t *testing.T) {
	e := newParityEnv(t)
	base := e.base("parity-co") + "/bank-rules"
	t.Run("web.banking.rules", func(t *testing.T) {
		e.t = t
		var options struct {
			Accounts []struct {
				ID   int64  `json:"id"`
				Name string `json:"name"`
			} `json:"accounts"`
		}
		e.json(http.MethodGet, base+"/options", "", e.bankingTok, http.StatusOK, &options)
		found := false
		for _, account := range options.Accounts {
			if account.ID == 5000 && account.Name == "Supplies" {
				found = true
			}
		}
		if !found {
			t.Fatalf("rule options = %+v", options.Accounts)
		}
		var rule ledger.BankRuleResult
		e.json(http.MethodPost, base, `{"name":"Supplies","match_type":"contains","match_pattern":"paper co",
			"action_account_id":5000,"priority":10}`, e.bankingTok, http.StatusCreated, &rule)
		if rule.ID == 0 || !rule.Active || rule.ActionAccountID != 5000 {
			t.Fatalf("rule = %+v", rule)
		}
		e.do(http.MethodPost, base, `{"name":"Bad","match_type":"contains","match_pattern":"x",
			"action_account_id":6001}`, e.bankingTok, http.StatusUnprocessableEntity)
		e.do(http.MethodGet, base+"/options", "", e.customersTok, http.StatusForbidden)
		otherBase := e.base("other-parity") + "/bank-rules"
		e.do(http.MethodGet, otherBase, "", e.otherTok, http.StatusOK)
		e.do(http.MethodGet, fmt.Sprintf("%s/%d", otherBase, rule.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodDelete, fmt.Sprintf("%s/%d", otherBase, rule.ID), "", e.otherTok, http.StatusNotFound)
		e.do(http.MethodGet, base, "", e.ownerTok, http.StatusOK)
	})
}

func TestParityRowsAssetsIndex(t *testing.T) {
	t.Run("web.assets.index", func(t *testing.T) {
		e := newParityEnv(t)
		base := e.base("parity-co") + "/assets"
		accum := e.account(1510, "1510", "Accumulated depreciation", "asset", "fixed_asset", "credit")
		depExpense := e.account(6500, "6500", "Depreciation expense", "expense", "expense", "debit")
		assetAccount := e.account(1500, "1500", "Equipment", "asset", "fixed_asset", "debit")
		var category struct {
			ID int64 `json:"id"`
		}
		e.json(http.MethodPost, e.base("parity-co")+"/asset-categories", fmt.Sprintf(`{
			"name":"Vehicles","asset_account_id":%d,"accum_depreciation_account_id":%d,
			"depreciation_expense_account_id":%d,"default_useful_life_months":24
		}`, assetAccount.GetInt64("public_id"), accum.GetInt64("public_id"), depExpense.GetInt64("public_id")),
			e.ownerTok, http.StatusCreated, &category)
		if category.ID == 0 {
			t.Fatal("asset category was not created")
		}
		create := func(number, name, serial, date string, cents ledger.Cents, status string, active bool) ledger.AssetResult {
			t.Helper()
			var out ledger.AssetResult
			disposed := ""
			if status == "disposed" {
				disposed = `,"disposed_at":"2026-03-01"`
			}
			e.json(http.MethodPost, base, fmt.Sprintf(`{"asset_no":%q,"name":%q,"serial_number":%q,"asset_category_id":%d,
			"asset_account_id":1500,"accum_depreciation_account_id":1510,"depreciation_expense_account_id":6500,
			"acquired_date":%q,"in_service_date":%q,"cost_cents":%d,"useful_life_months":24,
			"auto_depreciate":true,"status":%q,"is_active":%t%s}`, number, name, serial, category.ID, date, date, cents, status, active, disposed),
				e.accountingTok, http.StatusCreated, &out)
			return out
		}
		create("FA-1", "Lift", "SN-LIFT", "2026-01-01", 24000, "active", true)
		create("FA-2", "Forklift", "SN-FORK", "2026-02-01", 12000, "active", true)
		create("FA-3", "Old press", "SN-PRESS", "2025-12-01", 9000, "disposed", false)
		var secondCategory struct {
			ID int64 `json:"id"`
		}
		e.json(http.MethodPost, e.base("parity-co")+"/asset-categories", fmt.Sprintf(`{
			"name":"Tools","asset_account_id":%d,"accum_depreciation_account_id":%d,
			"depreciation_expense_account_id":%d,"default_useful_life_months":24
		}`, assetAccount.GetInt64("public_id"), accum.GetInt64("public_id"), depExpense.GetInt64("public_id")),
			e.ownerTok, http.StatusCreated, &secondCategory)
		if rec, err := e.app.FindFirstRecordByFilter("assets", "company = {:company} && asset_no = 'FA-2'",
			dbx.Params{"company": e.company.Id}); err == nil {
			cat, err := e.app.FindFirstRecordByFilter("asset_categories", "company = {:company} && public_id = {:id}",
				dbx.Params{"company": e.company.Id, "id": secondCategory.ID})
			if err != nil {
				t.Fatal(err)
			}
			rec.Set("asset_category", cat.Id)
			if err := e.app.Save(rec); err != nil {
				t.Fatal(err)
			}
		}
		var page struct {
			Items []ledger.AssetResult `json:"items"`
			Meta  struct {
				Page       int   `json:"page"`
				Total      int64 `json:"total"`
				TotalPages int   `json:"total_pages"`
				PerPage    int   `json:"per_page"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, base+"?q=FA-", "", e.accountingTok, http.StatusOK, &page)
		if page.Meta.Total != 2 || page.Meta.PerPage != 25 || len(page.Items) != 2 {
			t.Fatalf("asset list = %+v", page)
		}
		if page.Items[0].AssetNo != "FA-1" || page.Items[0].CostCents != 24000 {
			t.Fatalf("asset default sort = %+v", page.Items)
		}
		// The inactive asset appears only when asked for.
		e.json(http.MethodGet, base+"?q=FA-&inactive=1", "", e.accountingTok, http.StatusOK, &page)
		if page.Meta.Total != 3 {
			t.Fatalf("inactive assets = %+v", page)
		}
		// Search reaches the serial number.
		e.json(http.MethodGet, base+"?q=SN-PRESS&inactive=1", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].AssetNo != "FA-3" {
			t.Fatalf("serial search = %+v", page.Items)
		}
		// Category filter.
		e.json(http.MethodGet, base+fmt.Sprintf("?cat=%d&q=FA-", category.ID), "", e.accountingTok, http.StatusOK, &page)
		if page.Meta.Total != 1 || page.Items[0].AssetNo != "FA-1" {
			t.Fatalf("category filter = %+v", page)
		}
		var blankDate ledger.AssetResult
		e.json(http.MethodPost, base, `{"asset_no":"MISSING-DATE","name":"Manual asset","asset_account_id":1500,"acquired_date":"2026-01-01","cost_cents":2000}`, e.accountingTok, http.StatusCreated, &blankDate)
		if blankDate.Status != "in-service" || blankDate.InServiceDate != "" {
			t.Fatalf("manual asset = %+v", blankDate)
		}
		legacy, err := e.app.FindFirstRecordByFilter(ledger.CollectionAssets, "asset_no = 'FA-1'")
		if err != nil {
			t.Fatal(err)
		}
		legacy.Set("status", "active")
		if err := e.app.Save(legacy); err != nil {
			t.Fatal(err)
		}
		e.json(http.MethodGet, base+"?status=in-service", "", e.accountingTok, http.StatusOK, &page)
		if page.Meta.Total != 3 {
			t.Fatalf("in-service scope = %+v", page)
		}
		legacy.Set("status", "in-service")
		if err := e.app.Save(legacy); err != nil {
			t.Fatal(err)
		}
		// Status filter.
		e.json(http.MethodGet, base+"?status=disposed&inactive=1", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].AssetNo != "FA-3" {
			t.Fatalf("status filter = %+v", page.Items)
		}
		// Each sort, both directions. Only FA-1/FA-2 are active.
		type sortCase struct {
			field string
			asc   []string
			desc  []string
		}
		for _, test := range []sortCase{
			{"asset_no", []string{"FA-1", "FA-2"}, []string{"FA-2", "FA-1"}},
			{"name", []string{"FA-2", "FA-1"}, []string{"FA-1", "FA-2"}},
			{"acquired_date", []string{"FA-1", "FA-2"}, []string{"FA-2", "FA-1"}},
			{"cost_cents", []string{"FA-2", "FA-1"}, []string{"FA-1", "FA-2"}},
			{"status", []string{"FA-2", "FA-1"}, []string{"FA-2", "FA-1"}},
		} {
			for _, direction := range []string{"asc", "desc"} {
				e.json(http.MethodGet, base+"?q=FA-&sort="+test.field+"&dir="+direction, "", e.accountingTok, http.StatusOK, &page)
				want := test.asc
				if direction == "desc" {
					want = test.desc
				}
				if len(page.Items) != 2 || page.Items[0].AssetNo != want[0] || page.Items[1].AssetNo != want[1] {
					t.Fatalf("sort %s %s = %+v", test.field, direction, page.Items)
				}
			}
		}
		// Page windows and a page past the end.
		e.json(http.MethodGet, base+"?q=FA-&per_page=1&page=2", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 1 || page.Items[0].AssetNo != "FA-2" || page.Meta.Page != 2 || page.Meta.TotalPages != 2 {
			t.Fatalf("asset page 2 = %+v", page)
		}
		e.json(http.MethodGet, base+"?q=FA-&per_page=1&page=99", "", e.accountingTok, http.StatusOK, &page)
		if len(page.Items) != 0 || page.Meta.Total != 2 {
			t.Fatalf("asset page past end = %+v", page)
		}
		// Another company's category id is refused, never silently ignored.
		e.do(http.MethodGet, base+"?cat=987654", "", e.accountingTok, http.StatusNotFound)
		e.do(http.MethodGet, base, "", e.bankingTok, http.StatusForbidden)
		e.do(http.MethodGet, base, "", e.customersTok, http.StatusForbidden)
		e.do(http.MethodGet, e.base("other-parity")+"/assets", "", e.ownerTok, http.StatusNotFound)
	})
}
