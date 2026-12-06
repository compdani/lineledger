package backup

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
)

func TestReadMAUIAccounts(t *testing.T) {
	company := mauiTestCompany(
		mauiTestAccount(1, []byte{0, 8, 0, 0, 0x80, 0, 0, 9, 0, 1, 0, 0xff, 0xff}),
		mauiTestAccount(1, []byte{0, 8, 0, 0, 0x80, 0, 0, 9, 0, 2, 0, 0xff, 0xff}),
		mauiTestAccount(8, []byte("\x00\x01\x00Operating Bank\x00\xff\xff")),
		mauiTestAccount(12, []byte("\x00\x00\x00"+"5300\x00\x01\x00Supplies\x00\x08\x00\x0c\x00\x00\x00\xff\xff")),
		mauiTestAccount(13, []byte("\x00\x00\x00"+"5300.1\x00\x01\x00Caf\xe9 Supplies\x00\x07\x00\x0c\x00\x08\x00\x0c\x04\x00\x00\xff\xff")),
		mauiTestAccount(14, []byte("\x00\x01\x00Operating Bank\x00\x0e\x00\x0c\x00\x10\x00\x08\x00\x11\x00\x1e\x0b\xe7\x07\xff\xff")),
	)
	got, err := ReadMAUIAccounts(context.Background(), bytes.NewReader(company), int64(len(company)))
	if err != nil {
		t.Fatal(err)
	}
	want := []MAUIAccount{
		{ID: 8, Name: "Operating Bank"},
		{ID: 12, Number: "5300", Name: "Supplies", TypeCode: 12, Options: 12},
		{ID: 13, ParentID: 12, Number: "5300.1", Name: "Café Supplies", TypeCode: 12, Options: 0x40c},
		{ID: 14, Name: "Operating Bank", ServiceChargeID: 12, InterestID: 8},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("accounts = %+v, want %+v", got, want)
	}
}

func TestReadMAUIInspectionCountsCandidateFrames(t *testing.T) {
	terms := mauiTestAccount(21, []byte("\x00\x00\x00Net 30\x00\xff\xff"))
	terms[7] = 5
	custom := mauiTestAccount(22, []byte("\x00\x00\x00Synthetic custom term\x00\xff\xff"))
	custom[7] = 5
	payment := mauiTestAccount(23, []byte("\x00\x00\x00Check\x00\xff\xff"))
	payment[7] = 9
	nameIndex := mauiTestAccount(24, []byte("\x00\x00\x00Check\x00\xff\xff"))
	nameIndex[7] = 14
	badFrame := mauiTestAccount(25, []byte("\x00\x00\x00Cash\x00\x00\x00"))
	badFrame[7] = 9

	company := mauiTestCompany(terms, custom, payment, nameIndex, badFrame)
	accounts, candidates, err := ReadMAUIInspection(context.Background(), bytes.NewReader(company), int64(len(company)))
	if err != nil || len(accounts) != 0 || candidates.TermsCandidates != 2 || candidates.PaymentMethodCandidates != 1 {
		t.Fatalf("accounts = %d, evidence = %+v, error = %v", len(accounts), candidates, err)
	}
	company = mauiTestCompany(custom)
	_, candidates, err = ReadMAUIInspection(context.Background(), bytes.NewReader(company), int64(len(company)))
	if err != nil || candidates.TermsCandidates != 0 {
		t.Fatalf("unidentified group evidence = %+v, error = %v", candidates, err)
	}
}

func TestReadMAUIInspectionPreviewsRecognizedListLayouts(t *testing.T) {
	standard := mauiTestAccount(20, []byte("\x00\x00\x00Net 30\x00\x02\x00\x1e\x00\x06\x00\x05\x00\xff\xff"))
	standard[7] = 5
	discount := mauiTestAccount(21, []byte("\x00\x00\x002% 10 Net 30\x00\x02\x00\x1e\x00\x03\x00\x00\x00\x02\x00\x00\x00\x04\x00\x0a\x00\x06\x00\x05\x00\xff\xff"))
	discount[7] = 5
	otherLayout := mauiTestAccount(22, []byte("\x00\x00\x00Calendar term\x00\x02\x00\x1e\x00\x06\x00\x07\x00\xff\xff"))
	otherLayout[7] = 5
	payment := mauiTestAccount(23, []byte("\x00\x00\x00Check\x00\xff\xff"))
	payment[7] = 9
	nameless := mauiTestAccount(24, []byte("\x00\x01\x00\x01\x00\xff\xff"))
	nameless[7] = 9
	company := mauiTestCompany(standard, discount, otherLayout, payment, nameless)
	_, got, err := ReadMAUIInspection(context.Background(), bytes.NewReader(company), int64(len(company)))
	if err != nil || got.TermsCandidates != 3 || got.PaymentMethodCandidates != 2 {
		t.Fatalf("unexpected list candidate counts: %+v, %v", got, err)
	}
	wantTerms := []MAUITermPreview{
		{ID: 20, Name: "Net 30", DueDays: 30},
		{ID: 21, Name: "2% 10 Net 30", DueDays: 30, DiscountPercent: 2, DiscountDays: 10},
	}
	wantMethods := []MAUIPaymentMethodPreview{{ID: 23, Name: "Check"}}
	if !slices.Equal(got.Lists.Terms, wantTerms) || !slices.Equal(got.Lists.PaymentMethods, wantMethods) {
		t.Fatalf("unexpected lists: %+v", got.Lists)
	}
}

func TestReadMAUIAccountsRejectsInvalidInput(t *testing.T) {
	validRecord := mauiTestAccount(4, []byte("\x00\x01\x00Bank\x00\xff\xff"))
	valid := mauiTestCompany(validRecord)
	badSpan := slices.Clone(valid)
	badSpan[qbwBlockBytes+18]++
	badMarker := slices.Clone(valid)
	badMarker[qbwMagicOffset] = 'X'
	for _, tc := range []struct {
		name string
		data []byte
		want error
	}{
		{"bad signature", badMarker, ErrUnsupportedQBW},
		{"record span", badSpan, ErrCorrupt},
		{"truncated", valid[:len(valid)-1], ErrCorrupt},
		{"extra bytes", append(slices.Clone(valid), 0), ErrCorrupt},
		{"duplicate id", mauiTestCompany(validRecord, validRecord), ErrCorrupt},
		{"missing parent", mauiTestCompany(mauiTestAccount(4, []byte("\x00\x01\x00Child\x00\x07\x00\x05\x00\xff\xff"))), ErrCorrupt},
		{"unknown field", mauiTestCompany(mauiTestAccount(4, []byte("\x00\x01\x00Bank\x00\x40\x00\xff\xff"))), ErrUnsupportedQBW},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ReadMAUIAccounts(context.Background(), bytes.NewReader(tc.data), int64(len(valid)))
			if got != nil || !errors.Is(err, tc.want) {
				t.Fatalf("accounts = %+v, error = %v, want %v", got, err, tc.want)
			}
		})
	}
	if _, err := ReadMAUIAccounts(context.Background(), bytes.NewReader(valid), int64(len(valid)-1)); !errors.Is(err, ErrExpandedLimit) {
		t.Fatalf("expected an expansion limit error, got %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := ReadMAUIAccounts(ctx, bytes.NewReader(valid), int64(len(valid))); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation, got %v", err)
	}
}

func mauiTestAccount(id uint32, payload []byte) []byte {
	row := make([]byte, 9+len(payload))
	row[0], row[1], row[2], row[7] = byte(len(row)-1), 1, 0x80, 2
	binary.LittleEndian.PutUint32(row[3:], id)
	for i, b := range payload {
		row[9+i] = b ^ byte(i)
	}
	return row
}

func mauiTestCompany(records ...[]byte) []byte {
	company := make([]byte, 2*qbwBlockBytes)
	copy(company[qbwMagicOffset:], qbwMagic)
	binary.LittleEndian.PutUint32(company[qbwLengthOffset:], 1)
	page := company[qbwBlockBytes:]
	pos := 18
	for _, record := range records {
		pos += copy(page[pos:], record)
	}
	binary.LittleEndian.PutUint16(page[14:], uint16(len(records)))
	binary.LittleEndian.PutUint16(page[16:], uint16(len(page)-pos))
	return company
}
