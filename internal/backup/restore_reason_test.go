package backup

import "testing"

func TestRestoreRemapsLegacyStockAdjustmentReason(t *testing.T) {
	if got := remapRestoredValue("stock_adjustments", "reason", "count_correction"); got != "recount" {
		t.Fatalf("legacy reason = %v, want recount", got)
	}
	if got := remapRestoredValue("companies", "inventory_costing_method", ""); got != "fifo" {
		t.Fatalf("archive without a costing method = %v, want fifo", got)
	}
	for _, test := range []struct {
		table, field string
		value        any
	}{
		{"stock_adjustments", "reason", "write_off"},
		{"stock_adjustments", "notes", "count_correction"},
		{"items", "type", "count_correction"},
		{"companies", "inventory_costing_method", "weighted_average"},
	} {
		if got := remapRestoredValue(test.table, test.field, test.value); got != test.value {
			t.Fatalf("%s.%s remapped %v to %v", test.table, test.field, test.value, got)
		}
	}
}
