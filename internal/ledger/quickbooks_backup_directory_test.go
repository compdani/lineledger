package ledger

import (
	"testing"

	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

func TestQuickBooksBackupDirectorySourceEligibility(t *testing.T) {
	source := &backup.MAUIDirectoryPreview{
		Contacts: []backup.MAUIContactPreview{
			{ID: 1, Role: "customer", Name: "Acme"},
			{ID: 2, Role: "job", Name: "Acme:Site"},
			{ID: 3, Role: "job", Name: "Acme:Site:Garage"},
			{ID: 4, Role: "vendor", Name: "Example Σ"},
			{ID: 5, Role: "payee", Name: "Example ς"},
		},
		Classes: []backup.MAUIClassPreview{{ID: 1, Name: "Flat class"}},
		Totals:  map[string]int{"customer": 1, "job": 2, "vendor": 1, "payee": 1, "class": 1},
	}
	_, rows := quickBooksBackupDirectorySource(source, backupDirectoryEvidence{})
	subjobKey := QuickBooksBackupDirectoryKey{Role: "job", ID: 3}
	if got := rows[subjobKey]; got.Action != "ineligible" || got.Reason != "job_parent_unverified" {
		t.Fatalf("ambiguous stored job path = %+v", got)
	}
	review, rows := quickBooksBackupDirectorySource(source, backupDirectoryEvidence{Parents: map[uint32]uint32{3: 2}})
	if got := rows[subjobKey]; got.Action != "eligible" || got.Parent == nil || got.Parent.ID != 2 || got.Label != "Garage" {
		t.Fatalf("native nested job = %+v", got)
	}
	if review.Truncated || rows[QuickBooksBackupDirectoryKey{Role: "payee", ID: 5}].Reason != "duplicate_source_name" {
		t.Fatalf("Unicode-folded duplicate was accepted: %+v", review)
	}

	source.Totals["vendor"]++
	review, rows = quickBooksBackupDirectorySource(source, backupDirectoryEvidence{})
	if !review.Truncated || review.DecodedTotals["vendor"] != 2 || review.ShownTotals["vendor"] != 1 ||
		rows[QuickBooksBackupDirectoryKey{Role: "customer", ID: 1}].Reason != "source_list_truncated" ||
		rows[QuickBooksBackupDirectoryKey{Role: "class", ID: 1}].Action != "eligible" {
		t.Fatalf("bounded directory review = %+v", review)
	}
	review, _ = quickBooksBackupDirectorySource(nil, backupDirectoryEvidence{ScanLimited: true})
	if !review.Truncated || review.Diagnostic != "directory_scan_limited" {
		t.Fatalf("scan limit lost: %+v", review)
	}
}
