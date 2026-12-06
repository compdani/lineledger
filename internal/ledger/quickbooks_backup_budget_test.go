package ledger

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/compdani/lineledger/internal/quickbooks/backup"
)

func TestQuickBooksBackupBudgetRetainsBalanceTotalsAndExistingReview(t *testing.T) {
	stage := quickBooksBackupStage{
		quickBooksBackupReport: quickBooksBackupReport{
			ChartRestorable: true,
			Chart: &backup.ChartPreview{
				TotalRows: 1, PreviewRows: []backup.ChartPreviewRow{{FullName: "Customer control", NativeType: "AR"}},
			},
			Journal: &backup.MAUIJournalPreview{Splits: backup.MAUISplitCoverage{
				Groups: []backup.MAUIJournalGroup{{ID: 11}},
			}},
			OpenBalances: &backup.MAUIOpenBalances{
				Provisional: true, UnclassifiedPairs: 1,
				Receivables: &backup.MAUIOpenSide{
					DocumentCount: 3, OpenCents: 1500,
					Documents: []backup.MAUIOpenRow{{PartyName: strings.Repeat("x", quickBooksBackupReportBudget)}},
				},
			},
		},
		Accounts: []quickBooksBackupAccount{{ID: 37, Name: "Customer control", TypeCode: 1}},
	}
	if err := stage.fitBudget(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(stage)
	if err != nil || len(encoded) > quickBooksBackupReportBudget {
		t.Fatalf("expected bounded job result, got %d bytes: %v", len(encoded), err)
	}
	open := stage.OpenBalances
	if !open.SamplesOmitted || !open.Provisional || open.UnclassifiedPairs != 1 ||
		open.Receivables.DocumentCount != 3 || open.Receivables.OpenCents != 1500 || len(open.Receivables.Documents) != 0 {
		t.Fatalf("unexpected trimmed preview: %+v", open)
	}
	if !stage.ChartRestorable || len(stage.Accounts) != 1 || len(stage.Chart.PreviewRows) != 1 || len(stage.Journal.Splits.Groups) != 1 {
		t.Fatal("trimming the open balance samples affected another inspection path")
	}
}

func TestQuickBooksBackupReportKeepsTrialTotalsAndOldResults(t *testing.T) {
	var previous quickBooksBackupReport
	if err := json.Unmarshal([]byte(`{"format":"legacy_binary_qbb","diagnostic":"legacy_header_validated","decoder":"legacy-qbb-v6"}`), &previous); err != nil || previous.TrialBalance != nil {
		t.Fatalf("old report: %+v, %v", previous, err)
	}
	stage := quickBooksBackupStage{quickBooksBackupReport: quickBooksBackupReport{
		TrialBalance: &backup.MAUITrialBalance{
			AccountCount: 71, DebitCents: 35_263_719, CreditCents: 35_263_719,
			IncludedGroups: 860, ExcludedNonpostingGroups: 11, ZeroOnlyGroups: 4,
			ProjectionComplete: true, Balanced: true,
			Rows: []backup.MAUITrialBalanceRow{{
				Name: strings.Repeat("n", quickBooksBackupReportBudget), DebitCents: 35_263_719,
			}},
		},
	}}
	if err := stage.fitBudget(); err != nil {
		t.Fatal(err)
	}
	trial := stage.TrialBalance
	if !trial.SamplesOmitted || len(trial.Rows) != 0 || trial.AccountCount != 71 ||
		trial.DebitCents != 35_263_719 || trial.CreditCents != 35_263_719 ||
		trial.ExcludedNonpostingGroups != 11 || trial.ZeroOnlyGroups != 4 || !trial.ProjectionComplete {
		t.Fatalf("trial totals did not survive sample trimming: %+v", trial)
	}
}

func TestBackupRestoreCoveragePreviewsTrialBalance(t *testing.T) {
	coverage := backupRestoreCoverage(false, backup.FormatLegacy, "legacy_header_validated", backup.MAUIDiscovery{
		TrialBalance: &backup.MAUITrialBalance{AccountCount: 71, Limited: false},
	})
	var trial quickBooksBackupCoverage
	for _, row := range coverage {
		if row.Class == "trial_balance" {
			trial = row
		}
	}
	if trial.Status != "preview" || trial.CandidateRecords != 71 {
		t.Fatalf("trial coverage: %+v", trial)
	}
	limited := backupRestoreCoverage(false, backup.FormatLegacy, "legacy_header_validated", backup.MAUIDiscovery{
		TrialBalance: &backup.MAUITrialBalance{Limited: true},
	})
	for _, row := range limited {
		if row.Class == "trial_balance" && row.Status != "limited" {
			t.Fatalf("limited trial coverage: %+v", row)
		}
	}
}

func TestQuickBooksBackupBudgetKeepsInventoryTotals(t *testing.T) {
	stage := quickBooksBackupStage{quickBooksBackupReport: quickBooksBackupReport{
		Inventory: &backup.MAUIInventoryPreview{
			MAUIInventoryTotals:         backup.MAUIInventoryTotals{MovementCount: 3, ClosingAssetCents: 450},
			InventoryItems:              2,
			SupplementalCostEntries:     1,
			FractionalClosingQuantities: 1,
			Items: []backup.MAUIInventoryItemRow{{
				Name: strings.Repeat("n", quickBooksBackupReportBudget),
			}},
		},
	}}
	if err := stage.fitBudget(); err != nil {
		t.Fatal(err)
	}
	inventory := stage.Inventory
	if !inventory.SamplesOmitted || len(inventory.Items) != 0 || len(inventory.Movements) != 0 ||
		inventory.InventoryItems != 2 || inventory.MovementCount != 3 || inventory.ClosingAssetCents != 450 ||
		inventory.SupplementalCostEntries != 1 || inventory.FractionalClosingQuantities != 1 {
		t.Fatalf("inventory totals did not survive sample trimming: %+v", inventory)
	}
}
