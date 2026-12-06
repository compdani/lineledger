package postingtest

import (
	"net/http"
	"testing"
	"time"

	"github.com/compdani/lineledger/internal/ledger"
)

// TestLaravelNamedVoidListFilters proves every list whose stored status name
// differs from Laravel's accepts Laravel's name. Laravel's pages offer "draft"
// and "void" for a tax return (stored "prepared"/"voided"), and "void" for
// bills, invoices, credit memos, reimbursements and pay runs (stored
// "voided"). One subtest per list keeps a regression visible by list.
func TestLaravelNamedVoidListFilters(t *testing.T) {
	e := newParityEnv(t)
	now := time.Now().UTC()
	record := func(collection string, fields map[string]any) {
		t.Helper()
		fields["company"] = e.company.Id
		e.record(collection, fields)
	}
	total := func(t *testing.T, path string, want int64) {
		t.Helper()
		var page struct {
			Meta struct {
				Total int64 `json:"total"`
			} `json:"meta"`
		}
		e.json(http.MethodGet, path, "", e.ownerTok, http.StatusOK, &page)
		if page.Meta.Total != want {
			t.Fatalf("%s total = %d, want %d", path, page.Meta.Total, want)
		}
	}

	record("tax_returns", map[string]any{
		"public_id": 9001, "tax_return_no": "TR-LIST-DRAFT", "tax_agency": e.agency.Id,
		"period_start": "2026-01-01", "period_end": "2026-01-31", "status": "prepared",
		"net_tax_cents": 100, "created": now, "updated": now,
	})
	record("tax_returns", map[string]any{
		"public_id": 9002, "tax_return_no": "TR-LIST-VOID", "tax_agency": e.agency.Id,
		"period_start": "2026-02-01", "period_end": "2026-02-28", "status": "voided",
		"net_tax_cents": 200, "created": now, "updated": now,
	})
	t.Run("tax returns", func(t *testing.T) {
		base := e.base("parity-co") + "/tax-returns"
		total(t, base+"?status=draft", 1)
		total(t, base+"?status=void", 1)
		// The stored name still works for old links.
		total(t, base+"?status=voided", 1)
		e.json(http.MethodGet, e.base("other-parity")+"/tax-returns", "", e.ownerTok, http.StatusNotFound, nil)
	})

	bill := func(publicID int64, number, status string) {
		t.Helper()
		record(ledger.CollectionBills, map[string]any{
			"public_id": publicID, "bill_no": number, "bill_type": "vendor", "contact": e.vendor.Id,
			"bill_date": "2026-03-01", "due_date": "2026-04-01", "status": status,
			"subtotal_cents": 100, "total_cents": 100, "created": now, "updated": now,
		})
	}
	bill(9101, "BILL-LIST-DRAFT", "draft")
	bill(9102, "BILL-LIST-VOID", "voided")
	t.Run("bills", func(t *testing.T) {
		base := e.base("parity-co") + "/bills"
		total(t, base+"?status=void", 1)
		total(t, base+"?status=voided", 1)
	})

	record(ledger.CollectionInvoices, map[string]any{
		"public_id": 9201, "invoice_no": "INV-LIST-DRAFT", "contact": e.customer.Id,
		"invoice_date": "2026-03-01", "due_date": "2026-04-01", "status": "draft",
		"subtotal_cents": 100, "total_cents": 100, "created": now, "updated": now,
	})
	record(ledger.CollectionInvoices, map[string]any{
		"public_id": 9202, "invoice_no": "INV-LIST-VOID", "contact": e.customer.Id,
		"invoice_date": "2026-03-02", "due_date": "2026-04-02", "status": "voided",
		"subtotal_cents": 200, "total_cents": 200, "created": now, "updated": now,
	})
	t.Run("invoices", func(t *testing.T) {
		base := e.base("parity-co") + "/invoices"
		total(t, base+"?status=void", 1)
		total(t, base+"?status=voided", 1)
	})

	record(ledger.CollectionCreditMemos, map[string]any{
		"public_id": 9301, "credit_memo_no": "CM-LIST-DRAFT", "contact": e.customer.Id,
		"credit_memo_date": "2026-03-01", "status": "draft",
		"subtotal_cents": 100, "total_cents": 100, "created": now, "updated": now,
	})
	record(ledger.CollectionCreditMemos, map[string]any{
		"public_id": 9302, "credit_memo_no": "CM-LIST-VOID", "contact": e.customer.Id,
		"credit_memo_date": "2026-03-02", "status": "voided",
		"subtotal_cents": 200, "total_cents": 200, "created": now, "updated": now,
	})
	t.Run("credit memos", func(t *testing.T) {
		base := e.base("parity-co") + "/credit-memos"
		total(t, base+"?status=void", 1)
		total(t, base+"?status=voided", 1)
	})

	record(ledger.CollectionBills, map[string]any{
		"public_id": 9401, "bill_no": "REIM-LIST-DRAFT", "bill_type": "employee_reimbursement",
		"contact": e.employee.Id, "bill_date": "2026-03-01", "due_date": "2026-04-01",
		"status": "draft", "subtotal_cents": 100, "total_cents": 100, "created": now, "updated": now,
	})
	record(ledger.CollectionBills, map[string]any{
		"public_id": 9402, "bill_no": "REIM-LIST-VOID", "bill_type": "employee_reimbursement",
		"contact": e.employee.Id, "bill_date": "2026-03-02", "due_date": "2026-04-02",
		"status": "voided", "subtotal_cents": 200, "total_cents": 200, "created": now, "updated": now,
	})
	t.Run("reimbursements", func(t *testing.T) {
		base := e.base("parity-co") + "/reimbursements"
		total(t, base+"?status=void", 1)
		total(t, base+"?status=voided", 1)
	})

	payRun := func(publicID int64, number, status string) {
		t.Helper()
		record(ledger.CollectionPayRuns, map[string]any{
			"public_id": publicID, "pay_run_no": number, "pay_frequency": "monthly",
			"period_start": "2026-03-01", "period_end": "2026-03-31", "pay_date": "2026-03-31",
			"status": status, "gross_cents": 100, "employee_deductions_cents": 10,
			"net_cents": 90, "employer_contributions_cents": 5, "created": now, "updated": now,
		})
	}
	payRun(9501, "PR-LIST-DRAFT", "draft")
	payRun(9502, "PR-LIST-CALCULATED", "calculated")
	payRun(9503, "PR-LIST-PAID", "paid")
	payRun(9504, "PR-LIST-VOID", "voided")
	t.Run("pay runs", func(t *testing.T) {
		base := e.base("parity-co") + "/payroll/pay-runs"
		total(t, base+"?status=calculated", 1)
		total(t, base+"?status=paid", 1)
		total(t, base+"?status=void", 1)
		total(t, base+"?status=voided", 1)
	})
}
