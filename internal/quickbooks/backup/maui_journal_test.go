package backup

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"strings"
	"testing"
)

func TestMAUIJournalPreview(t *testing.T) {
	const posted = 2024<<16 | 1<<8 | 9
	const due = 2024<<16 | 2<<8 | 29
	memo := strings.Repeat("a", 112) + "Caf\xe9"
	fragment := journalTestSplit(101, 100, posted, 109, 1, 1229, memo, due)
	fragment[2] = 0 // A frame with the verified prefix and an opaque continuation.
	fragment[len(fragment)-1] = 0
	rows := [][]byte{
		journalTestSplit(103, 100, posted, 0, 0, 0, "", 0),
		journalTestSplit(109, 100, posted, 103, 2, -1229, "", 0),
		fragment,
		journalTestSplit(201, 200, posted, 202, 2, 850, "", 0),
		journalTestSplit(202, 200, posted, 0, 3, -850, "", 0),
		journalTestSplit(301, 300, posted, 0, 65535, 0, "", 0),
		journalTestSplit(401, 400, posted, 0, 2, 0, "", 0),
		mauiTestAccount(1, []byte("\x00\x01\x00Receivable\x00\x08\x00\x01\x00\x00\x00\xff\xff")),
		mauiTestAccount(2, []byte("\x00\x01\x00Sales\x00\x08\x00\x0a\x00\x00\x00\xff\xff")),
		mauiTestAccount(3, []byte("\x00\x01\x00Heading\x00\x08\x00\x0f\x00\x00\x00\xff\xff")),
		{3, 0x31, 0x80, 0},
		{3, 0x07, 0x80, 0},
	}
	// The direction-zero ID sorts after its reciprocal and sets the display orientation.
	rows = append(rows, journalTestLink(2, 1, 100, 103, 200, 201, -56, posted, 4, 0),
		journalTestLink(1, 2, 200, 201, 100, 103, -56, posted, 4, 1))

	company := mauiTestCompany(rows...)
	_, discovery, err := ReadMAUIInspection(t.Context(), bytes.NewReader(company), int64(len(company)))
	if err != nil || discovery.Journal == nil {
		t.Fatalf("no journal preview: %v", err)
	}
	preview := discovery.Journal
	splits := preview.Splits
	if splits.CandidateRecords != 7 || splits.OpaqueRecords != 1 || splits.InvalidRecords != 0 ||
		splits.DecodedGroups != 4 || splits.DecodedSplits != 7 || splits.PostingGroups != 1 ||
		splits.NonpostingGroups != 1 || splits.UnresolvedGroups != 2 {
		t.Fatalf("unexpected split counts: %+v", splits)
	}
	first := splits.Groups[0]
	var ids []uint32
	for _, split := range first.Splits {
		ids = append(ids, split.ID)
	}
	if first.Date != "2024-01-09" || !slices.Equal(ids, []uint32{101, 109, 103}) ||
		first.Splits[0].AccountID != 1 || first.Splits[0].AccountNativeType != "AR" ||
		first.Splits[0].AccountName != "Receivable" || *first.Splits[0].Cents != 1229 ||
		first.Splits[0].DueDate != "2024-02-29" || first.Splits[0].Reference != "Case-01" ||
		!strings.HasSuffix(first.Splits[0].Memo, "Café") || *first.Splits[1].Cents != -1229 ||
		first.Splits[2].AccountID != 0 || *first.Splits[2].Cents != 0 {
		t.Fatalf("unexpected chain: %+v", first)
	}
	applications := preview.Applications
	want := MAUIApplication{
		ID: 2, ReciprocalID: 1, Kind: "receivable_payment", DocumentGroup: 100, DocumentSplit: 103,
		RelatedGroup: 200, RelatedSplit: 201, Cents: -56, Date: "2024-01-09",
	}
	if applications.ReciprocalPairs != 1 || applications.ReceivablePayments != 1 ||
		applications.OpaqueRecords != 1 || !slices.Equal(applications.Samples, []MAUIApplication{want}) {
		t.Fatalf("unexpected applications: %+v", applications)
	}
}

func TestMAUIJournalRejectsInvalidChainsAndLinksIndependently(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	const badDate = 2024<<16 | 2<<8 | 30
	for _, tc := range []struct {
		name string
		rows [][]byte
	}{
		{"cycle", [][]byte{journalTestSplit(101, 100, date, 101, 1, 0, "", 0)}},
		{"missing", [][]byte{journalTestSplit(101, 100, date, 102, 1, 0, "", 0)}},
		{"cross-group", [][]byte{journalTestSplit(101, 100, date, 201, 1, 0, "", 0)}},
		{"orphan", [][]byte{journalTestSplit(101, 100, date, 0, 1, 0, "", 0), journalTestSplit(102, 100, date, 0, 1, 0, "", 0)}},
		{"duplicate", [][]byte{journalTestSplit(101, 100, date, 0, 1, 0, "", 0), journalTestSplit(101, 100, date, 0, 1, 0, "", 0)}},
		{"invalid-date", [][]byte{journalTestSplit(101, 100, badDate, 0, 1, 0, "", 0)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probe mauiJournalProbe
			for _, row := range tc.rows {
				probe.observe(row)
			}
			probe.observe(journalTestSplit(201, 200, date, 0, 1, 0, "", 0))
			probe.observe(journalTestLink(1, 2, 100, 101, 200, 201, -56, date, 4, 0))
			probe.observe(journalTestLink(2, 1, 200, 201, 100, 101, -56, date, 4, 1))
			preview, err := probe.finish(t.Context(), nil, nil)
			if err != nil || preview.Splits.InvalidRecords != len(tc.rows) || preview.Splits.DecodedGroups != 1 ||
				preview.Splits.DecodedSplits != 1 || preview.Applications.InvalidRecords != 2 {
				t.Fatalf("expected one independent chain and rejected applications: %+v, %v", preview, err)
			}
		})
	}
	for _, tc := range []struct {
		name   string
		change func(a, b []byte)
	}{
		{"wrong reciprocal", func(_, b []byte) { b[33]++ }},
		{"same direction", func(_, b []byte) { b[38] = 0 }},
		{"wrong kind", func(_, b []byte) { b[37]++ }},
		{"mismatched sign", func(_, b []byte) { b[23] = 0 }},
		{"malformed cents", func(a, b []byte) { a[24], b[24] = 100, 100 }},
		{"split in wrong group", func(a, b []byte) {
			binary.LittleEndian.PutUint32(a[11:], 201)
			binary.LittleEndian.PutUint32(b[15:], 201)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var probe mauiJournalProbe
			probe.observe(journalTestSplit(101, 100, date, 0, 1, 0, "", 0))
			probe.observe(journalTestSplit(201, 200, date, 0, 1, 0, "", 0))
			first := journalTestLink(1, 2, 100, 101, 200, 201, -56, date, 4, 0)
			second := journalTestLink(2, 1, 200, 201, 100, 101, -56, date, 4, 1)
			tc.change(first, second)
			probe.observe(first)
			probe.observe(second)
			for i, kind := range []byte{6, 8, 143} {
				id := uint32(10 + i*2)
				cents := int64(-798)
				if kind == 6 {
					cents = 798
				}
				probe.observe(journalTestLink(id, id+1, 100, 101, 200, 201, cents, date, kind, 0))
				probe.observe(journalTestLink(id+1, id, 200, 201, 100, 101, cents, date, kind, 1))
			}
			preview, err := probe.finish(t.Context(), nil, nil)
			if err != nil || preview.Splits.DecodedGroups != 2 || preview.Applications.InvalidRecords != 2 ||
				preview.Applications.ReciprocalPairs != 3 || preview.Applications.UnclassifiedPairs != 1 ||
				preview.Applications.ReceivablePayments != 0 || preview.Applications.PayablePayments != 1 ||
				preview.Applications.VendorCredits != 1 || len(preview.Applications.Samples) != 2 ||
				preview.Applications.Samples[0].Cents != 798 ||
				preview.Applications.Samples[1].Kind != "vendor_credit" || preview.Applications.Samples[1].Cents != -798 {
				t.Fatalf("expected one invalid pair and three independent pairs: %+v, %v", preview, err)
			}
		})
	}
}

func TestMAUIJournalCountsBeyondTheSampleAndBoundsCollection(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	var probe mauiJournalProbe
	for i := mauiJournalGroupSamples + 1; i >= 1; i-- {
		group := uint32(i * 100)
		for j := 1; j <= mauiJournalSplitSamples+1; j++ {
			next := group + uint32(j) + 1
			if j == mauiJournalSplitSamples+1 {
				next = 0
			}
			probe.observe(journalTestSplit(group+uint32(j), group, date, next, 1, 0, "", 0))
		}
	}
	for id := uint32(mauiApplicationSamples + 1); id > 0; id-- {
		probe.observe(journalTestLink(id, id+100, 100, 101, 200, 201, -1, date, 8, 0))
		probe.observe(journalTestLink(id+100, id, 200, 201, 100, 101, -1, date, 8, 1))
	}
	preview, err := probe.finish(t.Context(), []MAUIAccount{{ID: 1}}, nil)
	if err != nil || preview.Splits.DecodedGroups != mauiJournalGroupSamples+1 ||
		preview.Splits.DecodedSplits != (mauiJournalGroupSamples+1)*(mauiJournalSplitSamples+1) ||
		len(preview.Splits.Groups) != mauiJournalGroupSamples || preview.Splits.Groups[0].ID != 100 ||
		len(preview.Splits.Groups[0].Splits) != mauiJournalSplitSamples ||
		preview.Applications.VendorCredits != mauiApplicationSamples+1 ||
		len(preview.Applications.Samples) != mauiApplicationSamples || preview.Applications.Samples[0].ID != 1 {
		t.Fatalf("unexpected sampling: %+v, %v", preview, err)
	}

	var capped mauiJournalProbe
	link := journalTestLink(1, 2, 100, 101, 200, 201, -1, date, 6, 0)
	for range maxMAUIJournalRecords + 2 {
		capped.observe(link)
	}
	capped.observe(journalTestSplit(101, 100, date, 0, 1, 0, "", 0))
	preview, err = capped.finish(t.Context(), nil, nil)
	if err != nil || !preview.Applications.Limited || preview.Applications.CandidateRecords != maxMAUIJournalRecords+2 ||
		capped.links != nil || preview.Splits.DecodedGroups != 1 {
		t.Fatalf("link limit affected independent preview: %+v, %v", preview, err)
	}

	capped = mauiJournalProbe{}
	split := journalTestSplit(101, 100, date, 0, 1, 0, "", 0)
	for range maxMAUIJournalRecords + 2 {
		capped.observe(split)
	}
	capped.observe(link)
	preview, err = capped.finish(t.Context(), nil, nil)
	if err != nil || !preview.Splits.Limited || preview.Splits.CandidateRecords != maxMAUIJournalRecords+2 ||
		capped.splits != nil || preview.Applications.CandidateRecords != 1 || preview.Applications.ReciprocalPairs != 0 {
		t.Fatalf("split limit published unverified application endpoints: %+v, %v", preview, err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := capped.finish(ctx, nil, nil); err != context.Canceled {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func journalTestSplit(id, group, date, next uint32, account uint16, cents int64, memo string, due uint32) []byte {
	return journalTestPartySplit(id, group, date, next, account, 0, cents, memo, due)
}

func journalTestPartySplit(id, group, date, next uint32, account, party uint16, cents int64, memo string, due uint32) []byte {
	fields := []byte{0, 1, 0}
	fields = binary.LittleEndian.AppendUint32(fields, group)
	fields = append(fields, 2, 0)
	fields = binary.LittleEndian.AppendUint32(fields, date)
	if account != 0 {
		fields = append(fields, 4, 0)
		fields = binary.LittleEndian.AppendUint16(fields, account)
	}
	if party != 0 {
		fields = append(fields, 6, 0)
		fields = binary.LittleEndian.AppendUint16(fields, party)
	}
	fields = append(fields, 7, 0)
	fields = append(fields, journalTestAmount(cents)...)
	fields = append(fields, "\x08\x00Case-01\x00"...)
	if next != 0 {
		fields = append(fields, 9, 0)
		fields = binary.LittleEndian.AppendUint32(fields, next)
	}
	if memo != "" {
		fields = append(fields, 10, 0)
		fields = append(fields, memo...)
		fields = append(fields, 0)
	}
	if due != 0 {
		// Fields 0x0b–0x0f have observed widths and opaque values.
		fields = append(fields, "\x0b\x00\x00\x00\x00\x00\x00\x00\x0c\x00\x00\x00\x00\x00\x00\x00\x0e\x00\x00\x00\x10\x00"...)
		fields = binary.LittleEndian.AppendUint32(fields, due)
	}
	fields = append(fields, 0x11, 0, 0, 0, 0xff, 0xff)
	row := make([]byte, 8+len(fields))
	row[0], row[1], row[2] = byte(len(row)-1), 0x31, 0x80
	binary.LittleEndian.PutUint32(row[3:], id)
	for i, b := range fields {
		row[8+i] = b ^ (0x80 | byte(i&0x7f))
	}
	return row
}

func journalTestLink(id, reciprocal, left, leftSplit, right, rightSplit uint32, cents int64, date uint32, kind, dir byte) []byte {
	row := []byte{44, 7, 0x80}
	for _, value := range []uint32{id, left, leftSplit, rightSplit, right} {
		row = binary.LittleEndian.AppendUint32(row, value)
	}
	row = append(row, journalTestAmount(cents)...)
	row = binary.LittleEndian.AppendUint32(row, date)
	row = binary.LittleEndian.AppendUint32(row, reciprocal)
	return append(row, kind, dir, 0, 0, 0, 0, 0, 0)
}

func journalTestAmount(cents int64) []byte {
	var flag byte
	if cents == 0 {
		flag = 0x10
	}
	if cents < 0 {
		flag, cents = 2, -cents
	}
	return binary.LittleEndian.AppendUint32([]byte{flag, byte(cents % 100)}, uint32(cents/100))
}
