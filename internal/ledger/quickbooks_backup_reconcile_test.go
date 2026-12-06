package ledger

import (
	"testing"

	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

func TestStageQuickBooksBackupReconciliationReferences(t *testing.T) {
	rows := stageQuickBooksBackupAccounts([]backup.MAUIAccount{
		{ID: 1, Name: "Checking", TypeCode: 0, ServiceChargeID: 2, InterestID: 3},
		{ID: 2, Name: "Bank Service Charges", TypeCode: 12},
		{ID: 3, Name: "Interest Earned", TypeCode: 13},
		{ID: 4, Name: "Savings", TypeCode: 0, ServiceChargeID: 99, InterestID: 3},
		{ID: 5, Name: "Visa", TypeCode: 6, ServiceChargeID: 2},
		// Only bank and credit-card accounts keep references.
		{ID: 6, Name: "Receivables", TypeCode: 1, ServiceChargeID: 2, InterestID: 3},
	})
	want := map[uint32][2]uint32{1: {2, 3}, 2: {}, 3: {}, 4: {0, 3}, 5: {2, 0}, 6: {}}
	if len(rows) != len(want) {
		t.Fatalf("rows = %+v", rows)
	}
	for _, row := range rows {
		if got := [2]uint32{row.ServiceChargeID, row.InterestID}; got != want[row.ID] {
			t.Errorf("account %d references = %v, want %v", row.ID, got, want[row.ID])
		}
	}
}
