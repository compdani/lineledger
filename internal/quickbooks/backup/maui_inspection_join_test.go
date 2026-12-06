package backup

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMAUIInspectionJoinsDocumentsAndInventory(t *testing.T) {
	const date = inventoryPreviewTestDate
	rows := inspectionChart()
	rows = append(rows, inventoryPreviewTestItem(90, [6]byte{1, 0, 0, 1}, 100))
	rows = append(rows, inventoryPreviewTestCompanion(101, 90, 49, 100, 0, [6]byte{1, 0, 0, 1}))
	rows = append(rows,
		inspectionTestHead(101, 100, date, 102, 49, 100, 0x04, 0x12, 4),
		journalTestSplit(102, 100, date, 0, 56, -100, "", 0),
		inspectionTestHeader(100, 91002, date),
		inspectionTestHead(201, 200, date, 202, 45, 50, 0, 0x13, 9),
		journalTestSplit(202, 200, date, 0, 56, -50, "", 0),
		inspectionTestHeader(200, 91003, date),
		inspectionTestHead(301, 300, date, 302, 45, 20, 0, 0x12, 5),
		journalTestSplit(302, 300, date, 0, 56, -20, "", 0),
		inspectionTestHeader(300, 91004, date),
		inspectionTestHead(401, 400, date, 402, 45, 10, 0x04, 0x13, 3),
		journalTestSplit(402, 400, date, 0, 56, -10, "", 0),
		inspectionTestHeader(400, 91005, date),
	)
	discovery := inspectSyntheticMAUI(t, rows...)
	journal := discovery.Journal
	if journal == nil || journal.Splits.DecodedGroups != 4 || journal.Splits.DecodedSplits != 8 || journal.Splits.PostingGroups != 4 {
		t.Fatalf("journal counts: %+v", journal)
	}
	docs := journal.Documents
	if docs == nil || docs.DecodedHeaders != 4 || docs.Matched != 4 || docs.Rejected != 0 || docs.UnknownKinds != 1 || docs.Limited {
		t.Fatalf("document coverage: %+v", docs)
	}
	invoice := journalGroup(t, journal, 100)
	if invoice.JournalNumber != "91002" || invoice.DocumentType != "Invoice" || invoice.Settlement != "settled" {
		t.Fatalf("invoice identity: %+v", invoice)
	}
	bill := journalGroup(t, journal, 200)
	if bill.JournalNumber != "91003" || bill.DocumentType != "Bill" || bill.Settlement != "open" {
		t.Fatalf("bill identity: %+v", bill)
	}
	receipt := journalGroup(t, journal, 300)
	if receipt.JournalNumber != "91004" || receipt.DocumentType != "" || receipt.Settlement != "" {
		t.Fatalf("unsupported kind was exposed: %+v", receipt)
	}
	check := journalGroup(t, journal, 400)
	if check.DocumentType != "Check" || check.Settlement != "" || check.JournalNumber != "91005" {
		t.Fatalf("check settlement was exposed: %+v", check)
	}
	inventory := discovery.Inventory
	if inventory == nil || !inventory.BalancesVerified || inventory.InventoryItems != 1 || inventory.MovementCount != 1 ||
		inventory.SupplementalCostEntries != 0 || inventory.ClosingAssetCents != 100 || inventory.DirectAssetCents != 100 ||
		len(inventory.Movements) != 1 {
		t.Fatalf("inventory preview: %+v", inventory)
	}
	item, movement := inventory.Items[0], inventory.Movements[0]
	if item.IncomeAccountID != 45 || item.AssetAccountID != 49 || item.COGSAccountID != 52 || item.ClosingAssetCents != 100 {
		t.Fatalf("item accounts or amount: %+v", item)
	}
	if movement.JournalAccountID != 49 || movement.AssetAccountID != 49 || movement.COGSAccountID != 52 ||
		movement.DirectAssetCents != 100 || movement.SupplementalAssetCents != 0 || movement.Quantity != 1 {
		t.Fatalf("movement identity: %+v", movement)
	}
}

func TestMAUIInspectionRejectsJournalNumbersAndUnknownSuffixes(t *testing.T) {
	const date = inventoryPreviewTestDate
	shared := inspectSyntheticMAUI(t, append(inspectionChart(),
		inspectionTestHead(101, 100, date, 102, 45, 10, 0, 0x13, 4),
		journalTestSplit(102, 100, date, 0, 56, -10, "", 0),
		inspectionTestHead(201, 200, date, 202, 45, 10, 0, 0x13, 9),
		journalTestSplit(202, 200, date, 0, 56, -10, "", 0),
		inspectionTestHeader(100, 50, date),
		inspectionTestHeader(200, 50, date),
	)...)
	if shared.Journal.Documents.Matched != 0 || shared.Journal.Documents.Rejected != 2 {
		t.Fatalf("shared journal number: %+v", shared.Journal.Documents)
	}
	for _, group := range shared.Journal.Splits.Groups {
		if group.JournalNumber != "" {
			t.Fatalf("shared number was published: %+v", group)
		}
	}

	mismatch := inspectSyntheticMAUI(t, append(inspectionChart(),
		inspectionTestHead(101, 100, date, 0, 45, 10, 0, 0x13, 4),
		inspectionTestHeader(100, 60, date+1),
	)...)
	if mismatch.Journal.Documents.Matched != 0 || mismatch.Journal.Documents.Rejected != 1 ||
		journalGroup(t, mismatch.Journal, 100).JournalNumber != "" ||
		journalGroup(t, mismatch.Journal, 100).DocumentType != "Invoice" {
		t.Fatalf("date mismatch: %+v", mismatch.Journal)
	}

	duplicates := inspectSyntheticMAUI(t, append(inspectionChart(),
		inspectionTestHead(101, 100, date, 0, 45, 10, 0, 0x13, 4),
		inspectionTestHeader(100, 70, date),
		inspectionTestHeader(100, 71, date),
	)...)
	if duplicates.Journal.Documents.DecodedHeaders != 2 || duplicates.Journal.Documents.Rejected != 2 ||
		journalGroup(t, duplicates.Journal, 100).JournalNumber != "" {
		t.Fatalf("duplicate headers: %+v", duplicates.Journal.Documents)
	}

	rejected := inspectSyntheticMAUI(t, append(inspectionChart(),
		inspectionTestHead(101, 100, date, 0, 45, 10, 0, 0x14, 4),
		inspectionTestHeader(100, 80, date),
	)...)
	if rejected.Journal.Splits.DecodedGroups != 0 || rejected.Journal.Splits.InvalidRecords != 1 ||
		rejected.Journal.Documents.Rejected != 1 || rejected.Journal.Documents.UnknownKinds != 0 {
		t.Fatalf("0x14 suffix: %+v", rejected.Journal)
	}
}

func TestMAUIInspectionSurfacesInventoryLimits(t *testing.T) {
	const date = inventoryPreviewTestDate
	fractionalItem := inspectSyntheticMAUI(t, append(inspectionChart(),
		inventoryPreviewTestItem(90, [6]byte{1, 1, 0, 1}, 0),
	)...)
	if fractionalItem.Inventory == nil || fractionalItem.Inventory.FractionalClosingQuantities != 1 ||
		fractionalItem.Inventory.UnsupportedClosingQuantities != 1 || fractionalItem.Inventory.BalancesVerified ||
		fractionalItem.Inventory.Items[0].BalanceStatus != "unsupported_closing_quantity" {
		t.Fatalf("fractional closing: %+v", fractionalItem.Inventory)
	}

	fractionalMove := inspectSyntheticMAUI(t, append(inspectionChart(),
		inventoryPreviewTestItem(90, [6]byte{1}, 0),
		inventoryPreviewTestCompanion(101, 90, 49, 0, 0, [6]byte{1, 1, 0, 1}),
		journalTestSplit(101, 100, date, 102, 49, 100, "", 0),
		journalTestSplit(102, 100, date, 0, 56, -100, "", 0),
	)...)
	if fractionalMove.Inventory.FractionalMovementQuantities != 1 || fractionalMove.Inventory.UnsupportedMovementQuantities != 1 ||
		fractionalMove.Inventory.BalancesVerified {
		t.Fatalf("fractional movement: %+v", fractionalMove.Inventory)
	}

	ambiguous := inspectSyntheticMAUI(t, append(inspectionChart(),
		inventoryPreviewTestItem(90, [6]byte{1}, 0),
		journalTestSplit(101, 100, date, 102, 49, 100, "", 0),
		journalTestSplit(102, 100, date, 0, 56, -100, "", 0),
	)...)
	if ambiguous.Inventory.UnattributedAssetSplits != 1 || ambiguous.Inventory.BalancesVerified {
		t.Fatalf("unattributed asset: %+v", ambiguous.Inventory)
	}
}

func TestMAUIDocumentLimitWithholdsNumbers(t *testing.T) {
	var probe mauiJournalProbe
	probe.observe(journalTestSplit(101, 100, inventoryPreviewTestDate, 0, 1, 0, "", 0))
	probe.docDecoded = maxMAUIJournalRecords + 1
	probe.docLimited = true
	probe.docHeaders = []mauiDocumentHeader{{GroupID: 100, JournalNumber: 15, Date: inventoryPreviewTestDate}}
	preview, err := probe.finish(t.Context(), nil, nil)
	if err != nil || preview == nil || preview.Documents == nil || !preview.Documents.Limited ||
		preview.Documents.DecodedHeaders != maxMAUIJournalRecords+1 || preview.Documents.Matched != 0 ||
		preview.Documents.Rejected != 0 || preview.Splits.Groups[0].JournalNumber != "" {
		t.Fatalf("limited documents: %+v, %v", preview, err)
	}
}

func TestOriginalMAUIBackups(t *testing.T) {
	dir := os.Getenv("LINELEDGER_QBB_SAMPLES")
	if dir == "" {
		t.Skip("LINELEDGER_QBB_SAMPLES is not set")
	}
	names, err := filepath.Glob(filepath.Join(dir, "*.qbb"))
	if err != nil {
		t.Fatal(err)
	}
	matched := 0
	var summaries []string
	for _, name := range names {
		summary, ok := inspectOriginalBackup(t, name)
		summaries = append(summaries, summary)
		if ok {
			matched++
		}
	}
	if matched < 2 {
		t.Fatalf("matched %d original backups:\n%s", matched, joinLines(summaries))
	}
}

func inspectOriginalBackup(t *testing.T, name string) (string, bool) {
	t.Helper()
	src, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer src.Close()
	info, err := src.Stat()
	if err != nil {
		t.Fatal(err)
	}
	expanded, err := os.CreateTemp(t.TempDir(), "qbw")
	if err != nil {
		t.Fatal(err)
	}
	defer expanded.Close()
	result, err := ExtractLegacy(t.Context(), src, expanded, Limits{
		MaxCompressedBytes: info.Size() + 1, MaxExpandedBytes: 512 << 20,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := expanded.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	_, discovery, err := ReadMAUIInspection(t.Context(), expanded, result.ExpandedBytes)
	if err != nil || discovery.Journal == nil || discovery.Inventory == nil {
		return fmt.Sprintf("%d inspection error", info.Size()), false
	}
	journal, inventory := discovery.Journal, discovery.Inventory
	docs := journal.Documents
	ok := inventory.InventoryItems == 9 && inventory.MovementCount == 100 && inventory.SupplementalCostEntries == 65 &&
		inventory.ClosingAssetCents == 693708 && journal.Splits.DecodedGroups == 871 && journal.Splits.DecodedSplits == 3856 &&
		docs != nil && docs.Matched == 871 && docs.Rejected == 0 && docs.DecodedHeaders == 871
	summary := sprintfBackup(info.Size(), inventory, journal)
	return summary, ok
}

func sprintfBackup(size int64, inventory *MAUIInventoryPreview, journal *MAUIJournalPreview) string {
	docs := journal.Documents
	decoded, matched, rejected, unknown := 0, 0, 0, 0
	if docs != nil {
		decoded, matched, rejected, unknown = docs.DecodedHeaders, docs.Matched, docs.Rejected, docs.UnknownKinds
	}
	return fmt.Sprintf("%d items=%d movements=%d supplemental=%d closing=%d groups=%d splits=%d verified=%t fractional=%d/%d ambiguous=%d documents=%d/%d/%d/%d",
		size, inventory.InventoryItems, inventory.MovementCount, inventory.SupplementalCostEntries, inventory.ClosingAssetCents,
		journal.Splits.DecodedGroups, journal.Splits.DecodedSplits, inventory.BalancesVerified,
		inventory.FractionalClosingQuantities, inventory.FractionalMovementQuantities, inventory.UnattributedAssetSplits,
		decoded, matched, rejected, unknown)
}

func joinLines(lines []string) string {
	return strings.Join(lines, "\n")
}

func inspectSyntheticMAUI(t *testing.T, rows ...[]byte) MAUIDiscovery {
	t.Helper()
	company := mauiTestCompany(rows...)
	_, discovery, err := ReadMAUIInspection(t.Context(), bytes.NewReader(company), int64(len(company)))
	if err != nil {
		t.Fatal(err)
	}
	return discovery
}

func journalGroup(t *testing.T, journal *MAUIJournalPreview, id uint32) MAUIJournalGroup {
	t.Helper()
	for _, group := range journal.Splits.Groups {
		if group.ID == id {
			return group
		}
	}
	t.Fatalf("missing journal group %d", id)
	return MAUIJournalGroup{}
}

func inspectionChart() [][]byte {
	return [][]byte{
		inspectionTestAccount(45, "Income", 10),
		inspectionTestAccount(49, "Inventory", 2),
		inspectionTestAccount(52, "Cost", 11),
		inspectionTestAccount(56, "Bank", 0),
	}
}

func inspectionTestAccount(id uint32, name string, typeCode byte) []byte {
	payload := append([]byte{0, 1, 0}, name...)
	payload = append(payload, 0, 8, 0, typeCode, 0, 0, 0, 0xff, 0xff)
	return mauiTestAccount(id, payload)
}

func inspectionTestHeader(group, number, date uint32) []byte {
	payload := make([]byte, 27)
	binary.LittleEndian.PutUint32(payload[3:], number)
	binary.LittleEndian.PutUint16(payload[7:], 1)
	binary.LittleEndian.PutUint16(payload[13:], 2)
	binary.LittleEndian.PutUint16(payload[19:], 3)
	binary.LittleEndian.PutUint32(payload[21:], date)
	payload[25], payload[26] = 0xff, 0xff
	frame := make([]byte, 11+len(payload))
	frame[0], frame[1], frame[2] = byte(len(frame)-1), 0x08, 0x80
	binary.LittleEndian.PutUint32(frame[3:], group)
	for i, value := range payload {
		frame[11+i] = value ^ (0x80 | byte(i&0x7f))
	}
	return frame
}

func inspectionTestHead(id, group, date, next uint32, account uint16, cents int64, flags uint32, high, kind uint16) []byte {
	fields := []byte{0, 1, 0}
	fields = binary.LittleEndian.AppendUint32(fields, group)
	fields = append(fields, 2, 0)
	fields = binary.LittleEndian.AppendUint32(fields, date)
	fields = append(fields, 3, 0)
	fields = binary.LittleEndian.AppendUint32(fields, flags)
	if account != 0 {
		fields = append(fields, 4, 0)
		fields = binary.LittleEndian.AppendUint16(fields, account)
	}
	fields = append(fields, 7, 0)
	fields = append(fields, journalTestAmount(cents)...)
	if next != 0 {
		fields = append(fields, 9, 0)
		fields = binary.LittleEndian.AppendUint32(fields, next)
	}
	if high != 0x13 {
		fields = binary.LittleEndian.AppendUint16(fields, high)
		fields = append(fields, 1, 0)
	}
	if high == 0x11 || high == 0x12 || high == 0x13 {
		fields = append(fields, 0x13, 0)
		fields = binary.LittleEndian.AppendUint16(fields, kind)
	}
	fields = append(fields, 0xff, 0xff)
	row := make([]byte, 8+len(fields))
	row[0], row[1], row[2] = byte(len(row)-1), 0x31, 0x80
	binary.LittleEndian.PutUint32(row[3:], id)
	for i, value := range fields {
		row[8+i] = value ^ (0x80 | byte(i&0x7f))
	}
	return row
}
