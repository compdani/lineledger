package backup

import (
	"bytes"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestReadMAUITransactions(t *testing.T) {
	const date = inventoryPreviewTestDate
	memo := strings.Repeat("long memo ", 15)
	long := journalTestPartySplit(402, 400, date, 403, 52, 7, 6, memo, 0)
	first := slices.Clone(long[:100])
	first[0], first[2] = byte(len(first)-1), 0
	tail := append([]byte{0, 0x31, 0x81, 0, 0, 0, 0, 0}, long[100:]...)
	tail[0], tail[3], tail[4] = byte(len(tail)-1), long[3], long[4]

	rows := inspectionChart()
	rows = append(rows,
		// Check #91005: bank credit, then a cost line split across two frames.
		inspectionTestHead(401, 400, date, 402, 56, -10, 0, 0x13, 3),
		first, tail,
		journalTestSplit(403, 400, date, 0, 52, 4, "", 0),
		inspectionTestHeader(400, 91005, date),
		// A duplicate split ID invalidates the group.
		journalTestSplit(501, 500, date, 0, 56, 0, "", 0),
		journalTestSplit(501, 500, date, 0, 56, 0, "", 0),
		// The chain points at a split that is not there.
		journalTestSplit(601, 600, date, 602, 56, 0, "", 0),
		// Unknown account 99 leaves the group unresolved but readable.
		journalTestSplit(701, 700, date, 702, 56, 5, "", 0),
		journalTestSplit(702, 700, date, 0, 99, -5, "", 0),
	)
	company := mauiTestCompany(rows...)
	history, err := ReadMAUITransactions(t.Context(), bytes.NewReader(company), int64(len(company)))
	if err != nil {
		t.Fatal(err)
	}
	// Reading the history in the inspection pass leaves the inspection as it
	// was and yields the same transactions.
	_, plain, err := ReadMAUIInspection(t.Context(), bytes.NewReader(company), int64(len(company)))
	if err != nil {
		t.Fatal(err)
	}
	_, joined, both, err := ReadMAUIInspectionWithHistory(t.Context(), bytes.NewReader(company), int64(len(company)))
	if err != nil || both == nil {
		t.Fatalf("inspection with history: %v", err)
	}
	if !reflect.DeepEqual(plain, joined) || !reflect.DeepEqual(both.Transactions, history.Transactions) ||
		!reflect.DeepEqual(both.Unreadable, history.Unreadable) {
		t.Fatalf("one-pass read differs:\n%+v\n%+v", plain.Journal, joined.Journal)
	}
	if len(history.Accounts) != 4 || len(history.Transactions) != 2 {
		t.Fatalf("history: %d accounts, %+v", len(history.Accounts), history.Transactions)
	}
	check := history.Transactions[0]
	if check.GroupID != 400 || check.JournalNumber != "91005" || check.Date != "2024-05-06" ||
		check.KindCode != 3 || check.DocumentType != "Check" || check.Classification != "posting_candidate" {
		t.Fatalf("check: %+v", check)
	}
	want := []MAUITransactionLine{
		{SplitID: 401, AccountID: 56, Cents: -10},
		{SplitID: 402, AccountID: 52, ContactID: 7, Cents: 6, Reference: "Case-01", Memo: memo},
		{SplitID: 403, AccountID: 52, Cents: 4, Reference: "Case-01"},
	}
	if !slices.Equal(check.Lines, want) {
		t.Fatalf("check lines:\n got %+v\nwant %+v", check.Lines, want)
	}
	if other := history.Transactions[1]; other.GroupID != 700 || other.Classification != "unresolved" || other.JournalNumber != "" || len(other.Lines) != 2 {
		t.Fatalf("unresolved group: %+v", other)
	}
	wantUnreadable := []MAUIUnreadableTransaction{
		{GroupID: 500, Date: "2024-05-06", Lines: 2, Reason: MAUIUnreadableInvalidLine},
		{GroupID: 600, Date: "2024-05-06", Lines: 1, Reason: MAUIUnreadableBrokenChain},
	}
	if !slices.Equal(history.Unreadable, wantUnreadable) {
		t.Fatalf("unreadable: %+v", history.Unreadable)
	}
}
