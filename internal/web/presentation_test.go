package web

import (
	"fmt"
	"testing"
)

func TestReconciliationReportCarriesTheBladeFigures(t *testing.T) {
	var detail BankReconciliationDetail
	detail.BeginningBalanceCents, detail.EndingBalanceCents = 1000, 1600
	detail.ServiceChargeCents, detail.InterestEarnedCents = 50, 20
	detail.DepositsTotalCents, detail.DepositsCount = 900, 2
	detail.PaymentsTotalCents, detail.PaymentsCount = 300, 1
	detail.ClearedBalanceCents, detail.DifferenceCents = 1570, 30
	tables := reconciliationReport(detail).Tables
	want := []string{"Beginning balance 1000", "Ending balance 1600", "Service charge 50", "Interest earned 20",
		"Cleared deposits (2) 900", "Cleared payments (1) 300", "Cleared balance 1570"}
	if len(tables) != 3 || len(tables[0].Rows) != len(want) {
		t.Fatalf("reconciliation tables = %+v", tables)
	}
	for i, row := range tables[0].Rows {
		if got := fmt.Sprintf("%v %v", row.Values["label"], row.Values["amount"]); got != want[i] {
			t.Errorf("row %d = %s, want %s", i, got, want[i])
		}
	}
	for i, total := range []string{"Difference 30", "Subtotal 900", "Subtotal 300"} {
		label := tables[i].Totals["label"]
		if i > 0 {
			label = tables[i].Totals["date"]
		}
		if got := fmt.Sprintf("%v %v", label, tables[i].Totals["amount"]); got != total {
			t.Errorf("total %d = %s, want %s", i, got, total)
		}
	}
}

func TestSearchStatusLabel(t *testing.T) {
	for status, want := range map[string]string{"": "", "void": "Void", "voided": "Void", "partially_paid": "Partially paid"} {
		if got := searchStatusLabel(status); got != want {
			t.Errorf("%q = %q, want %q", status, got, want)
		}
	}
}
