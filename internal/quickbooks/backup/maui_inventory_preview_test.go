package backup

import (
	"encoding/binary"
	"testing"
)

var inventoryPreviewTestAccounts = []MAUIAccount{
	{ID: 45, TypeCode: 10}, {ID: 49, TypeCode: 2}, {ID: 52, TypeCode: 11},
	{ID: 56, TypeCode: 0}, {ID: 60, TypeCode: 15},
}

const inventoryPreviewTestDate = 2024<<16 | 5<<8 | 6

func TestMAUIInventoryPreviewReconcilesNativeClosing(t *testing.T) {
	var probe mauiInventoryProbe
	var journal mauiJournalProbe
	probe.observe(inventoryPreviewTestItem(91, [6]byte{1}, 0))
	probe.observe(inventoryPreviewTestItem(90, [6]byte{1, 0, 0, 1}, 430))

	receipt := inventoryPreviewTestCompanion(101, 90, 49, 800, -30, [6]byte{1, 0, 0, 2})
	extended := append(append([]byte(nil), receipt...), 0x10, 0x20, 0x30, 0x40)
	extended[0] = byte(len(extended) - 1)
	probe.observe(extended)
	probe.observe(receipt)
	inventoryPreviewTestChain(&journal, 100, 49, 56, 800)

	probe.observe(inventoryPreviewTestCompanion(201, 90, 45, -500, -340, [6]byte{0x11}))
	inventoryPreviewTestChain(&journal, 200, 45, 56, -500)
	probe.observe(inventoryPreviewTestCompanion(301, 90, 45, -500, -340, [6]byte{3, 0, 0, 1}))
	inventoryPreviewTestChain(&journal, 300, 45, 60, -500)

	report := finishInventoryPreviewTest(t, &probe, &journal, true)
	if !report.BalancesVerified || report.DecodedItems != 2 || report.MappedItems != 2 ||
		report.MovementCount != 2 || report.MovementGroups != 2 || report.SupplementalCostEntries != 2 ||
		report.ImplicitUnitMovements != 1 || report.NonpostingCompanions != 1 ||
		report.ClosingMatches != 2 || report.ZeroStockItemsWithoutMoves != 1 ||
		report.AssetChangeCents != 430 || report.ClosingAssetCents != 430 || report.ClosingQuantity != 1 ||
		report.DirectAssetCents != 800 || report.SupplementalAssetCents != -370 || report.SupplementalCOGSCents != 370 {
		t.Fatalf("unexpected inventory coverage or balances: %+v", report)
	}
	if len(report.Items) != 2 || report.Items[0].ID != 90 || report.Items[0].QuantityChange != 1 ||
		report.Items[0].BalanceStatus != "closing_match" || report.Items[1].BalanceStatus != "zero_stock_without_movements" {
		t.Fatalf("unexpected item rows: %+v", report.Items)
	}
	if len(report.Movements) != 2 || report.Movements[1].JournalAccountID != 45 ||
		report.Movements[1].AssetAccountID != 49 || report.Movements[1].COGSAccountID != 52 ||
		report.Movements[1].DirectAssetCents != 0 || report.Movements[1].SupplementalCOGSCents != 340 {
		t.Fatalf("unexpected movement rows: %+v", report.Movements)
	}
}

func TestMAUIInventoryPreviewRejectsIncompleteMatches(t *testing.T) {
	for _, tc := range []struct {
		name    string
		setup   func(*mauiInventoryProbe, *mauiJournalProbe)
		skip    bool
		counter func(*MAUIInventoryPreview) bool
	}{
		{
			name: "broken chain",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -1, 0, [6]byte{1}))
				j.observe(journalTestSplit(101, 100, inventoryPreviewTestDate, 102, 45, -1, "", 0))
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.JournalIncomplete && r.UnclassifiedCompanions == 1 },
		},
		{
			name: "unresolved chain",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -1, 0, [6]byte{1}))
				j.observe(journalTestSplit(101, 100, inventoryPreviewTestDate, 0, 45, -1, "", 0))
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.JournalIncomplete && r.UnclassifiedCompanions == 1 },
		},
		{
			name: "missing classification callback",
			setup: func(_ *mauiInventoryProbe, j *mauiJournalProbe) {
				inventoryPreviewTestChain(j, 100, 45, 56, -1)
			},
			skip:    true,
			counter: func(r *MAUIInventoryPreview) bool { return r.JournalIncomplete },
		},
		{
			name: "opaque journal",
			setup: func(_ *mauiInventoryProbe, j *mauiJournalProbe) {
				j.observe([]byte{3, 0x31, 0, 0})
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.JournalIncomplete },
		},
		{
			name: "fractional movement",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -1, 0, [6]byte{1, 1}))
				inventoryPreviewTestChain(j, 100, 45, 56, -1)
			},
			counter: func(r *MAUIInventoryPreview) bool {
				return r.UnsupportedMovementQuantities == 1 && r.FractionalMovementQuantities == 1
			},
		},
		{
			name: "conflicting copies of a split",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -1, 0, [6]byte{1}))
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -1, -1, [6]byte{1}))
				inventoryPreviewTestChain(j, 100, 45, 56, -1)
			},
			counter: func(r *MAUIInventoryPreview) bool {
				return r.ConflictingCompanions == 1 && r.Items[0].ConflictingMovements
			},
		},
		{
			name: "companion with malformed amount",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				row := inventoryPreviewTestCompanion(101, 90, 45, -1, 0, [6]byte{1})
				row[21] = 100
				p.observe(row)
				inventoryPreviewTestChain(j, 100, 45, 56, -1)
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.InvalidCompanions == 1 },
		},
		{
			name: "companion amount differs from journal",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -2, 0, [6]byte{1}))
				inventoryPreviewTestChain(j, 100, 45, 56, -1)
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.InvalidCompanions == 1 },
		},
		{
			name: "companion without a native split",
			setup: func(p *mauiInventoryProbe, _ *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 90, 45, -1, 0, [6]byte{1}))
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.UnclassifiedCompanions == 1 },
		},
		{
			name: "unknown item",
			setup: func(p *mauiInventoryProbe, j *mauiJournalProbe) {
				p.observe(inventoryPreviewTestCompanion(101, 999, 45, -1, 0, [6]byte{1}))
				inventoryPreviewTestChain(j, 100, 45, 56, -1)
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.UnknownItemCompanions == 1 },
		},
		{
			name: "asset split without companion",
			setup: func(_ *mauiInventoryProbe, j *mauiJournalProbe) {
				inventoryPreviewTestChain(j, 100, 49, 56, 1)
			},
			counter: func(r *MAUIInventoryPreview) bool { return r.UnattributedAssetSplits == 1 },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probe mauiInventoryProbe
			var journal mauiJournalProbe
			probe.observe(inventoryPreviewTestItem(90, [6]byte{1}, 0))
			tc.setup(&probe, &journal)
			report := finishInventoryPreviewTest(t, &probe, &journal, !tc.skip)
			if report.BalancesVerified || report.ClosingMatches != 1 || report.MovementCount != 0 || !tc.counter(report) {
				t.Fatalf("incomplete data passed reconciliation: %+v", report)
			}
		})
	}
}

func TestMAUIInventoryPreviewItemCoverage(t *testing.T) {
	var probe mauiInventoryProbe
	probe.observe(inventoryPreviewTestItem(88, [6]byte{1}, 0))
	probe.observe(inventoryPreviewTestItem(88, [6]byte{1}, 1))
	probe.observe(inventoryPreviewTestItem(89, [6]byte{1, 1}, 0))
	probe.observe(inventoryPreviewTestItem(90, [6]byte{1, 0, 0, 1}, 100))
	probe.observe(inventoryPreviewTestItem(91, [6]byte{1}, 0))
	probe.observe(inventoryPreviewTestItem(91, [6]byte{1}, 0))
	report, err := probe.finish(t.Context(), inventoryPreviewTestAccounts, nil)
	if err != nil || report.BalancesVerified || !report.JournalIncomplete || report.InventoryItems != 4 ||
		report.ConflictingItems != 1 || report.FractionalClosingQuantities != 1 ||
		report.UnsupportedClosingQuantities != 1 || report.ItemsMissingMovements != 1 ||
		report.ZeroStockItemsWithoutMoves != 1 || report.ClosingAssetCents != 100 {
		t.Fatalf("unexpected metadata and movements coverage: %+v, %v", report, err)
	}
	if report.Items[0].BalanceStatus != "unsupported_closing_quantity" ||
		report.Items[1].BalanceStatus != "missing_movements" {
		t.Fatalf("unexpected item statuses: %+v", report.Items)
	}

	var unmapped mauiInventoryProbe
	unmapped.observe(inventoryPreviewTestItem(90, [6]byte{1}, 0))
	// Account IDs exist but the native types do not match the item's fields.
	accounts := []MAUIAccount{{ID: 45, TypeCode: 11}, {ID: 49, TypeCode: 2}, {ID: 52, TypeCode: 10}}
	report, err = unmapped.finish(t.Context(), accounts, nil)
	if err != nil || report.BalancesVerified || !report.JournalIncomplete || report.MappedItems != 0 || report.Items[0].BalanceStatus != "unmapped_accounts" {
		t.Fatalf("wrong native account types accepted: %+v, %v", report, err)
	}
}

func TestMAUIInventoryPreviewZeroStockWithoutJournalRecords(t *testing.T) {
	var probe mauiInventoryProbe
	var journal mauiJournalProbe
	probe.observe(inventoryPreviewTestItem(91, [6]byte{1}, 0))
	if preview, err := journal.finish(t.Context(), inventoryPreviewTestAccounts, nil); err != nil || preview != nil {
		t.Fatalf("empty journal: %v %+v", err, preview)
	}
	report, err := probe.finish(t.Context(), inventoryPreviewTestAccounts, &journal)
	if err != nil || report == nil || !report.BalancesVerified || report.JournalIncomplete ||
		report.ZeroStockItemsWithoutMoves != 1 || report.ClosingMatches != 1 || report.MovementCount != 0 {
		t.Fatalf("zero stock without journal records: %+v, %v", report, err)
	}

	unclassified, err := probe.finish(t.Context(), inventoryPreviewTestAccounts, nil)
	if err != nil || unclassified == nil || unclassified.BalancesVerified || !unclassified.JournalIncomplete ||
		unclassified.ZeroStockItemsWithoutMoves != 1 {
		t.Fatalf("nil journal verified balances: %+v, %v", unclassified, err)
	}
}

func TestMAUIInventoryPreviewBoundsSamplesAndCollection(t *testing.T) {
	var probe mauiInventoryProbe
	var journal mauiJournalProbe
	const count = max(mauiInventoryItemSamples, mauiInventorySplitSamples) + 1
	for i := uint32(count); i > 0; i-- {
		itemID := uint16(90 + i)
		groupID := i * 100
		probe.observe(inventoryPreviewTestItem(uint32(itemID), [6]byte{1, 0, 0, 1}, 1))
		probe.observe(inventoryPreviewTestCompanion(groupID+1, itemID, 49, 1, 0, [6]byte{1, 0, 0, 1}))
		inventoryPreviewTestChain(&journal, groupID, 49, 56, 1)
	}
	report := finishInventoryPreviewTest(t, &probe, &journal, true)
	if !report.BalancesVerified || !report.SamplesOmitted || report.MovementCount != count ||
		report.ClosingMatches != count || report.ClosingAssetCents != count ||
		len(report.Items) != mauiInventoryItemSamples || len(report.Movements) != mauiInventorySplitSamples ||
		report.Items[0].ID != 91 || report.Movements[0].SplitID != 101 {
		t.Fatalf("unexpected sample or totals: %+v", report)
	}

	for i := uint32(1_000); len(probe.items) < maxMAUIInventoryListRecords; i++ {
		probe.items[i] = mauiInventoryListRecord{}
	}
	for i := uint32(10_000); len(probe.companions) < maxMAUIInventoryCompanions; i++ {
		probe.companions[i] = mauiInventoryCompanionRecord{}
	}
	probe.observe(inventoryPreviewTestItem(1, [6]byte{1}, 0))
	probe.observe(inventoryPreviewTestCompanion(1, 1, 49, 1, 0, [6]byte{1}))
	report, err := probe.finish(t.Context(), inventoryPreviewTestAccounts, &journal)
	if err != nil || !report.Limited || report.BalancesVerified ||
		len(probe.items) != maxMAUIInventoryListRecords || len(probe.companions) != maxMAUIInventoryCompanions {
		t.Fatalf("inventory limit not enforced: limited=%t, err=%v", probe.limited, err)
	}
}

func finishInventoryPreviewTest(t *testing.T, probe *mauiInventoryProbe, journal *mauiJournalProbe, observeGroups bool) *MAUIInventoryPreview {
	t.Helper()
	if _, err := journal.finish(t.Context(), inventoryPreviewTestAccounts, nil); err != nil {
		t.Fatal(err)
	}
	if observeGroups {
		accounts := make(map[uint32]MAUIAccount)
		for _, account := range inventoryPreviewTestAccounts {
			accounts[account.ID] = account
		}
		for id, group := range journal.groups {
			if !group.invalid {
				if row, ok := journal.walkGroup(t.Context(), id, group.count, accounts, nil); ok {
					probe.observeGroup(id, row.Classification)
				}
			}
		}
	}
	report, err := probe.finish(t.Context(), inventoryPreviewTestAccounts, journal)
	if err != nil || report == nil {
		t.Fatalf("missing inventory preview: %v", err)
	}
	return report
}

func inventoryPreviewTestChain(journal *mauiJournalProbe, group uint32, first, second uint16, cents int64) {
	journal.observe(journalTestSplit(group+1, group, inventoryPreviewTestDate, group+2, first, cents, "", 0))
	journal.observe(journalTestSplit(group+2, group, inventoryPreviewTestDate, 0, second, -cents, "", 0))
}

func inventoryPreviewTestItem(id uint32, quantity [6]byte, value int64) []byte {
	payload := []byte{0, 0, 0, 1, 0, 0, 0, 2, 0, 'P', 0, 5, 0, 45, 0, 0x1e, 0, 49, 0, 0x1f, 0, 52, 0, 0x20, 0}
	payload = append(payload, quantity[:]...)
	// The native zero-value item omits the closing value field.
	if value != 0 {
		payload = append(payload, 0x21, 0)
		payload = append(payload, journalTestAmount(value)...)
	}
	row := inventoryItemTestFrame(append(payload, 0xff, 0xff))
	binary.LittleEndian.PutUint32(row[3:], id)
	return row
}

func inventoryPreviewTestCompanion(id uint32, item, account uint16, line, cost int64, quantity [6]byte) []byte {
	row := make([]byte, 42)
	copy(row, []byte{41, 0x0d, 0x80})
	binary.LittleEndian.PutUint32(row[3:], id)
	row[7] = 0x22
	binary.LittleEndian.PutUint16(row[8:], item)
	binary.LittleEndian.PutUint16(row[18:], account)
	copy(row[20:26], journalTestAmount(line))
	copy(row[26:32], journalTestAmount(cost))
	copy(row[32:38], quantity[:])
	return row
}
