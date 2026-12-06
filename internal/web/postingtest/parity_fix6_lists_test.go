package postingtest

import (
	"fmt"
	"net/http"
	"testing"
)

// TestParityFix6PayrollEmployeeListRequests calls exactly what the payroll
// employee list and every employee/contact picker now sends: role=employee,
// active=true, a legal 100-row limit, then the returned cursor. The old client
// asked for limit=200, which the server refuses with 400, so this guards both
// the refusal threshold and that every employee past the first page is
// reachable. The journal picker walks the shared directory without a role, so
// its active=true&limit=100 request is covered too.
func TestParityFix6PayrollEmployeeListRequests(t *testing.T) {
	e := newParityEnv(t)
	for i := 0; i < 130; i++ {
		e.contact(int64(7000+i), fmt.Sprintf("Payroll Employee %03d", i), map[string]any{
			"is_employee": true,
			"email":       fmt.Sprintf("employee%03d@example.test", i),
		})
	}
	// An inactive employee must never be requested by the payroll list.
	inactive := e.contact(7999, "Retired Employee", map[string]any{"is_employee": true})
	inactive.Set("is_active", false)
	if err := e.app.Save(inactive); err != nil {
		t.Fatal(err)
	}
	contacts := e.base("parity-co") + "/contacts"

	type contactPage struct {
		Items []struct {
			ID          int64  `json:"id"`
			DisplayName string `json:"display_name"`
		} `json:"items"`
		NextAfter *int64 `json:"next_after"`
		Meta      struct {
			Page    int   `json:"page"`
			PerPage int   `json:"per_page"`
			Total   int64 `json:"total"`
		} `json:"meta"`
	}

	t.Run("web.payroll.employees.index", func(t *testing.T) {
		e.t = t
		seen := map[int64]bool{}
		cursor := ""
		for page := 0; page < 10; page++ {
			var result contactPage
			e.json(http.MethodGet, contacts+"?role=employee&active=true&limit=100"+cursor, "",
				e.employeesTok, http.StatusOK, &result)
			if len(result.Items) > 100 {
				t.Fatalf("page returned %d rows above the server limit", len(result.Items))
			}
			for _, row := range result.Items {
				if row.ID == 7999 {
					t.Fatalf("inactive employee leaked into the payroll list")
				}
				seen[row.ID] = true
			}
			if result.NextAfter == nil {
				break
			}
			cursor = fmt.Sprintf("&after=%d", *result.NextAfter)
		}
		if len(seen) != 131 { // 130 new + Pat Employee from the fixture.
			t.Fatalf("employee cursor walk saw %d employees, want 131", len(seen))
		}
		// The old client shape is still refused; the server limit is what makes
		// the 100-row walk mandatory.
		e.do(http.MethodGet, contacts+"?role=employee&active=true&limit=200", "", e.employeesTok, http.StatusBadRequest)
	})

	t.Run("web.purchase.contacts.picker", func(t *testing.T) {
		e.t = t
		for i := 0; i < 105; i++ {
			e.contact(int64(8000+i), fmt.Sprintf("Vendor %03d", i), map[string]any{
				"is_vendor": true,
				"email":     fmt.Sprintf("vendor%03d@example.test", i),
			})
		}
		seen := map[int64]bool{}
		cursor := ""
		for page := 0; page < 10; page++ {
			var result contactPage
			e.json(http.MethodGet, contacts+"?role=vendor&active=true&limit=100"+cursor, "",
				e.vendorsTok, http.StatusOK, &result)
			for _, row := range result.Items {
				seen[row.ID] = true
			}
			if result.NextAfter == nil {
				break
			}
			cursor = fmt.Sprintf("&after=%d", *result.NextAfter)
		}
		if len(seen) != 106 { // 105 new + Paper Vendor from the fixture.
			t.Fatalf("vendor cursor walk saw %d vendors, want 106", len(seen))
		}
	})

	t.Run("web.journal.contacts.picker", func(t *testing.T) {
		e.t = t
		var first contactPage
		e.json(http.MethodGet, contacts+"?active=true&limit=100", "", e.ownerTok, http.StatusOK, &first)
		if len(first.Items) != 100 || first.NextAfter == nil {
			t.Fatalf("journal contact picker first page = %d rows, next=%v", len(first.Items), first.NextAfter)
		}
		var second contactPage
		e.json(http.MethodGet, fmt.Sprintf("%s?active=true&limit=100&after=%d", contacts, *first.NextAfter), "",
			e.ownerTok, http.StatusOK, &second)
		if len(second.Items) == 0 || len(second.Items)+len(first.Items) < 131 {
			t.Fatalf("journal contact picker stopped after %d + %d rows", len(first.Items), len(second.Items))
		}
	})
}

// TestPayrollChequeListIsNotCapped proves the pay-run screen gets every cheque
// for a company. Laravel loads the whole relation (no pager), so a hard
// 100-row server cap silently hid the rest.
func TestPayrollChequeListIsNotCapped(t *testing.T) {
	e := newParityEnv(t)
	for i := 0; i < 101; i++ {
		employee := e.contact(int64(9800+i), fmt.Sprintf("Cheque Employee %03d", i), map[string]any{"is_employee": true})
		run := e.record("pay_runs", map[string]any{
			"public_id": 9500 + i, "company": e.company.Id, "pay_run_no": fmt.Sprintf("RUN-CAP-%03d", i),
			"pay_frequency": "monthly", "period_start": "2026-09-01", "period_end": "2026-09-30",
			"pay_date": "2026-09-30", "status": "posted", "gross_cents": 100, "net_cents": 100,
		})
		item := e.record("pay_run_items", map[string]any{
			"public_id": 9600 + i, "company": e.company.Id, "pay_run": run.Id, "contact": employee.Id,
		})
		e.record("payroll_cheques", map[string]any{
			"public_id": 9700 + i, "company": e.company.Id, "pay_run": run.Id, "pay_run_item": item.Id,
			"payee_contact": employee.Id, "bank_account": e.bank.Id,
			"cheque_no": fmt.Sprintf("CAP-%03d", i), "cheque_date": "2026-09-30",
			"payee_name": "Pat Employee", "status": "posted", "amount_cents": 100,
		})
	}
	// Another company's check is never listed.
	foreign := e.contact(9950, "Foreign Employee", map[string]any{"is_employee": true}, e.other)
	foreignBank := e.account(9951, "1951", "Foreign Bank", "asset", "bank", "debit", e.other)
	foreignRun := e.record("pay_runs", map[string]any{
		"public_id": 9952, "company": e.other.Id, "pay_run_no": "RUN-FOREIGN",
		"pay_frequency": "monthly", "period_start": "2026-09-01", "period_end": "2026-09-30",
		"pay_date": "2026-09-30", "status": "posted", "gross_cents": 100, "net_cents": 100,
	})
	foreignItem := e.record("pay_run_items", map[string]any{
		"public_id": 9953, "company": e.other.Id, "pay_run": foreignRun.Id, "contact": foreign.Id,
	})
	e.record("payroll_cheques", map[string]any{
		"public_id": 9954, "company": e.other.Id, "pay_run": foreignRun.Id, "pay_run_item": foreignItem.Id,
		"payee_contact": foreign.Id, "bank_account": foreignBank.Id, "cheque_no": "FOREIGN-1", "cheque_date": "2026-09-30",
		"payee_name": "Foreign Employee", "status": "posted", "amount_cents": 100,
	})
	var list struct {
		Items []struct {
			ID       int64 `json:"id"`
			PayRunID int64 `json:"pay_run_id"`
		} `json:"items"`
	}
	e.json(http.MethodGet, e.base("parity-co")+"/payroll/cheques", "", e.payrollTok, http.StatusOK, &list)
	if len(list.Items) != 101 {
		t.Fatalf("payroll cheque list = %d rows, want 101", len(list.Items))
	}
	if list.Items[0].ID != 9800 || list.Items[0].PayRunID != 9600 || list.Items[100].PayRunID != 9500 {
		t.Fatalf("payroll checks lost their pay-run IDs: first %+v; last %+v", list.Items[0], list.Items[100])
	}
}
