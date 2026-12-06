package backup

import "testing"

const (
	openTestPosted = 2024<<16 | 1<<8 | 9
	openTestDue    = 2024<<16 | 2<<8 | 29
	openTestAR     = 415
	openTestAP     = 607
	openTestOffset = 930
)

func TestMAUIOpenBalancesApplicationsAndDiagnostics(t *testing.T) {
	rows := [][]byte{
		journalTestPartySplit(701, 700, openTestPosted, 702, openTestAR, 7, 99, "", 0),
		journalTestPartySplit(702, 700, openTestPosted, 0, 995, 7, -99, "", 0),
		journalTestPartySplit(801, 800, openTestPosted, 802, openTestAR, 7, 99, "", 0),
		journalTestPartySplit(802, 800, openTestPosted, 0, openTestAP, 7, -99, "", 0),
		journalTestPartySplit(901, 900, openTestPosted, 901, openTestAR, 7, 99, "", 0),
		journalTestPartySplit(1101, 1100, openTestPosted, 1102, openTestOffset, 8, -500, "", 0),
		journalTestPartySplit(1102, 1100, openTestPosted, 0, openTestAR, 7, 500, "", 0),
		journalTestLink(21, 22, 100, 102, 900, 901, -500, openTestPosted, 4, 0),
		{3, 7, 0x80, 0},
		{3, 0x31, 0x80, 0},
	}
	for _, txn := range []struct {
		group          uint32
		account, party uint16
		cents          int64
	}{
		{100, openTestAR, 7, 1200}, {200, openTestAR, 7, -350},
		{300, openTestAP, 8, -900}, {400, openTestAP, 8, 700}, {500, openTestAP, 8, 200},
		{600, openTestAP, 8, -450}, {1000, openTestAR, 0, 99}, {1200, openTestAR, 9, -50},
		{1300, openTestAR, 7, 210}, {1400, openTestAR, 7, -20},
	} {
		openTestTransaction(&rows, txn.group, txn.account, txn.party, txn.cents)
	}
	openTestPair(&rows, 2, 100, 200, -300, 4)
	openTestPair(&rows, 4, 100, 200, 50, 4)
	openTestPair(&rows, 6, 300, 400, -700, 6)
	openTestPair(&rows, 8, 300, 500, -200, 8)
	openTestPair(&rows, 10, 600, 400, -100, 143) // An unclassified pair may affect the bill.
	openTestPair(&rows, 12, 100, 1200, -50, 4)   // Different party IDs.
	openTestPair(&rows, 14, 1300, 1400, -30, 4)  // Source overapplication flags the document too.

	accounts := []MAUIAccount{
		{ID: 900, Name: "Receivables"}, {ID: openTestAR, ParentID: 900, TypeCode: 1, Number: "1200", Name: "Trade"},
		{ID: openTestAP, TypeCode: 5}, {ID: openTestOffset}, {ID: 995, TypeCode: 15},
	}
	var probe mauiJournalProbe
	for _, row := range rows {
		probe.observe(row)
	}
	open := newMAUIOpenProbe(accounts, nil)
	journal, err := probe.finish(t.Context(), accounts, open)
	if err != nil {
		t.Fatal(err)
	}
	result, err := open.finish(t.Context(), journal, len(probe.groups))
	if err != nil {
		t.Fatal(err)
	}
	if result == nil || !result.Provisional || result.RejectedChains != 1 || result.NonpostingChains != 1 ||
		result.UnclassifiedPairs != 1 || result.RejectedLinkRecords != 1 || result.OpaqueLinkRecords != 1 ||
		result.OpaqueSplitRecords != 1 {
		t.Fatalf("unexpected coverage: %+v", result)
	}
	ar, ap := result.Receivables, result.Payables
	if ar.DocumentCount != 2 || ar.OpenCents != 1130 || ar.CreditCount != 2 || ar.UnappliedCents != -150 ||
		ar.AmbiguousPartyGroups != 2 || ar.AmbiguousAccountGroups != 1 || ar.InconsistentBalanceGroups != 1 ||
		ar.GroupsWithUnresolvedLinks != 4 {
		t.Fatalf("unexpected receivables: %+v", ar)
	}
	if ap.DocumentCount != 1 || ap.OpenCents != 450 || ap.CreditCount != 0 || ap.UnappliedCents != 0 ||
		ap.AmbiguousAccountGroups != 1 || ap.GroupsWithUnresolvedLinks != 2 || !ap.Documents[0].HasUnresolvedLinks {
		t.Fatalf("unexpected payables: %+v", ap)
	}
	doc := ar.Documents[0]
	if doc != (MAUIOpenRow{
		GroupID: 100, ControlSplitID: 101, AccountID: openTestAR, AccountNumber: "1200",
		AccountName: "Receivables:Trade", PartyID: 7,
		Date: "2024-01-09", DueDate: "2024-02-29", Reference: "Case-01",
		OriginalCents: 1200, BalanceCents: 950, HasUnresolvedLinks: true,
	}) || ar.Unapplied[0].BalanceCents != -100 || !ar.Documents[1].HasUnresolvedLinks {
		t.Fatalf("unexpected document or credit projection: %+v", ar)
	}
}

func TestMAUIOpenBalancesTotalsCoverRowsBeyondDeterministicSamples(t *testing.T) {
	var probe mauiJournalProbe
	for i := mauiOpenDocumentSamples + 1; i >= 1; i-- {
		var rows [][]byte
		openTestTransaction(&rows, uint32(i*10), openTestAR, 7, 31)
		for _, row := range rows {
			probe.observe(row)
		}
	}
	accounts := []MAUIAccount{{ID: openTestAR, TypeCode: 1}, {ID: openTestOffset, TypeCode: 0}}
	calculate := func() *MAUIOpenBalances {
		t.Helper()
		open := newMAUIOpenProbe(accounts, map[uint32]MAUIContactPreview{7: {ID: 7, Role: "job", Name: "Customer:Job"}})
		journal, err := probe.finish(t.Context(), accounts, open)
		if err != nil {
			t.Fatal(err)
		}
		result, err := open.finish(t.Context(), journal, len(probe.groups))
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	result := calculate()
	side := result.Receivables
	if side.DocumentCount != mauiOpenDocumentSamples+1 || side.OpenCents != 31*(mauiOpenDocumentSamples+1) ||
		len(side.Documents) != mauiOpenDocumentSamples || side.Documents[0].GroupID != 10 ||
		side.Documents[len(side.Documents)-1].GroupID != mauiOpenDocumentSamples*10 ||
		side.Documents[0].PartyName != "Customer:Job" || result.Payables != nil {
		t.Fatalf("unexpected bounded preview: %+v", result)
	}

	// A capped link stream leaves the independent transaction preview readable.
	probe.preview = MAUIJournalPreview{Splits: MAUISplitCoverage{CandidateRecords: len(probe.splits)}}
	probe.preview.Applications.Limited = true
	result = calculate()
	if !result.Limited || result.Receivables != nil {
		t.Fatalf("published balances from a capped link stream: %+v", result)
	}
}

func openTestTransaction(rows *[][]byte, group uint32, account, party uint16, cents int64) {
	*rows = append(*rows,
		journalTestPartySplit(group+2, group, openTestPosted, 0, openTestOffset, 0, -cents, "", 0),
		journalTestPartySplit(group+1, group, openTestPosted, group+2, account, party, cents, "", openTestDue),
	)
}

func openTestPair(rows *[][]byte, id, document, related uint32, cents int64, kind byte) {
	// The direction-zero record sorts after its reciprocal.
	*rows = append(*rows,
		journalTestLink(id, id-1, document, document+2, related, related+1, cents, openTestPosted, kind, 0),
		journalTestLink(id-1, id, related, related+1, document, document+2, cents, openTestPosted, kind, 1),
	)
}

func TestMAUIOpenBalancesClearsResolvedSupplementalLinkWarnings(t *testing.T) {
	received := [6]byte{1, 0, 0, 15, 0, 0}
	rows := append(inspectionChart(),
		inspectionTestAccount(openTestAP, "Payable", 5),
		inventoryPreviewTestItem(90, [6]byte{1, 0, 0, 15}, 450),
		inventoryPreviewTestCompanion(301, 90, 49, 450, 0, received),
		inventoryPreviewTestCompanion(402, 90, 49, 450, 0, received),
		inspectionTestHead(301, 300, openTestPosted, 302, 49, 450, 0, 0x13, 0x11),
		journalTestSplit(302, 300, openTestPosted, 0, 56, -450, "", 0),
		openTestHeadWithParty(401, 400, openTestPosted, 402, openTestAP, 8, -450, uint16(mauiDocumentBill)),
		journalTestSplit(402, 400, openTestPosted, 0, 49, 450, "", 0),
		journalTestLinkRaw(10, 9, 300, 301, 400, 402, received, openTestPosted, 143, 0),
		journalTestLinkRaw(9, 10, 400, 402, 300, 301, received, openTestPosted, 143, 1),
	)
	discovery := inspectSyntheticMAUI(t, rows...)
	if discovery.Journal == nil || discovery.OpenBalances == nil || discovery.OpenBalances.Payables == nil {
		t.Fatalf("missing journal or payable preview: %+v", discovery)
	}
	apps := discovery.Journal.Applications
	if apps.ReciprocalPairs != 1 || apps.SupplementalPairs != 1 || apps.UnclassifiedPairs != 0 {
		t.Fatalf("expected one resolved supplemental pair: %+v", apps)
	}
	open := discovery.OpenBalances
	ap := open.Payables
	if !open.Provisional || open.UnclassifiedPairs != 0 || ap.DocumentCount != 1 || ap.OpenCents != 450 ||
		ap.GroupsWithUnresolvedLinks != 0 || ap.Documents[0].HasUnresolvedLinks {
		t.Fatalf("resolved supplemental link should clear warning without changing balance: %+v / %+v", open, ap)
	}
}

func openTestHeadWithParty(id, group, date, next uint32, account, party uint16, cents int64, kind uint16) []byte {
	row := journalTestPartySplit(id, group, date, next, account, party, cents, "", openTestDue)
	// Replace trailing 0x11, 0, 0, 0, 0xff, 0xff with 0x13, 0, kind(le16), 0xff, 0xff.
	plain := make([]byte, len(row)-8)
	for i := range plain {
		plain[i] = row[8+i] ^ (0x80 | byte(i&0x7f))
	}
	plain = plain[:len(plain)-6]
	plain = append(plain, 0x13, 0, byte(kind), byte(kind>>8), 0xff, 0xff)
	out := make([]byte, 8+len(plain))
	out[0], out[1], out[2] = byte(len(out)-1), 0x31, 0x80
	copy(out[3:7], row[3:7])
	for i, b := range plain {
		out[8+i] = b ^ (0x80 | byte(i&0x7f))
	}
	return out
}

func journalTestLinkRaw(id, reciprocal, left, leftSplit, right, rightSplit uint32, amount [6]byte, date uint32, kind, dir byte) []byte {
	row := journalTestLink(id, reciprocal, left, leftSplit, right, rightSplit, 0, date, kind, dir)
	copy(row[23:29], amount[:])
	return row
}
