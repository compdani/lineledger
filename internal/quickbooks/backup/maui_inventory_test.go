package backup

import (
	"encoding/binary"
	"testing"
)

func TestDecodeMAUIInventoryItem(t *testing.T) {
	row := inventoryItemTestFrame([]byte{
		0, 0, 0, 0x41, 0, 0, 0,
		2, 0, 'P', 'a', 'r', 't', ' ', 0xe9, 0,
		3, 0, 'D', 0,
		5, 0, 81, 0,
		0x1e, 0, 82, 0,
		0x1f, 0, 83, 0,
		0x20, 0, 1, 0, 0, 3, 1, 0,
		0x21, 0, 0, 45, 0x81, 0, 0, 0,
		0xff, 0xff,
	})
	item, ok := decodeMAUIInventoryItem(row)
	want := mauiInventoryItem{
		ID: 910, Name: "Part é", Options: 0x41, IncomeAccount: 81,
		AssetAccount: 82, COGSAccount: 83, OnHandQuantity: [6]byte{1, 0, 0, 3, 1}, ValueCents: 12945,
	}
	if !ok || item != want {
		t.Fatalf("decoded item %+v, valid %t", item, ok)
	}
	if quantity, ok := mauiWholeInventoryQuantity(item.OnHandQuantity); !ok || quantity != 259 {
		t.Fatalf("decoded stock quantity %d, valid %t", quantity, ok)
	}

	for _, offset := range []int{9 + 3, len(row) - 1} {
		bad := append([]byte(nil), row...)
		bad[offset] ^= 2
		if _, ok := decodeMAUIInventoryItem(bad); ok {
			t.Fatalf("accepted changed item frame at offset %d", offset)
		}
	}
}

func TestResolveMAUIInventoryMovement(t *testing.T) {
	item := mauiInventoryItem{ID: 910, AssetAccount: 82, IncomeAccount: 81, COGSAccount: 83}
	tests := []struct {
		name             string
		account          uint16
		line, supplement [6]byte
		quantity         [6]byte
		wantLineCents    int64
		wantQuantity     int64
		wantDirect       int64
		wantSupplement   int64
		wantImplicit     bool
		wantOK           bool
	}{
		{
			name: "purchase with inventory cost adjustment", account: 82,
			line: [6]byte{0, 20, 3}, supplement: [6]byte{2, 5, 1},
			quantity: [6]byte{1, 0, 0, 2}, wantLineCents: 320, wantQuantity: 2,
			wantDirect: 320, wantSupplement: -105, wantOK: true,
		},
		{
			name: "sale", account: 81,
			line: [6]byte{2, 40, 7}, supplement: [6]byte{2, 20, 3},
			quantity: [6]byte{3, 0, 0, 2}, wantLineCents: -740, wantQuantity: -2,
			wantSupplement: -320, wantOK: true,
		},
		{
			name: "sale with implicit unit", account: 81,
			line: [6]byte{2, 40, 7}, supplement: [6]byte{2, 20, 3},
			quantity: [6]byte{0x11}, wantLineCents: -740, wantQuantity: -1,
			wantSupplement: -320, wantImplicit: true, wantOK: true,
		},
		{
			name: "zero-value receipt", account: 82,
			quantity: [6]byte{1}, wantOK: true,
		},
		{
			name: "unsupported fractional quantity", account: 82,
			quantity: [6]byte{1, 20}, wantOK: false,
		},
		{
			name: "omitted quantity without sale evidence", account: 81,
			quantity: [6]byte{0x11}, wantOK: false,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			row := make([]byte, 42)
			copy(row, []byte{41, 0x0d, 0x80})
			binary.LittleEndian.PutUint32(row[3:], 520)
			row[7] = 0x22
			binary.LittleEndian.PutUint16(row[8:], uint16(item.ID))
			binary.LittleEndian.PutUint16(row[18:], tc.account)
			copy(row[20:], tc.line[:])
			copy(row[26:], tc.supplement[:])
			copy(row[32:], tc.quantity[:])
			companion, ok := decodeMAUIInventorySplit(row)
			if !ok {
				t.Fatal("rejected companion")
			}
			long := append(row, 0x10, 0x20, 0x30, 0x40)
			long[0] = 45
			if other, ok := decodeMAUIInventorySplit(long); !ok || other != companion {
				t.Fatalf("distinct companion for matching extended frame: %+v, valid %t", other, ok)
			}

			split := mauiSplit{
				MAUIJournalSplit: MAUIJournalSplit{ID: 520, AccountID: tc.account, Cents: &tc.wantLineCents},
				group:            510,
			}
			movement, ok := resolveMAUIInventoryMovement(item, companion, split, "posting_candidate")
			if ok != tc.wantOK {
				t.Fatalf("movement valid %t, want %t", ok, tc.wantOK)
			}
			if !ok {
				return
			}
			want := mauiInventoryMovement{
				GroupID: split.group, SplitID: split.ID, ItemID: item.ID,
				Quantity: tc.wantQuantity, NativeQuantity: tc.quantity, ImplicitUnit: tc.wantImplicit,
				DirectAssetCents: tc.wantDirect, SupplementalCents: tc.wantSupplement,
				AssetAccount: item.AssetAccount, COGSAccount: item.COGSAccount,
			}
			if movement != want {
				t.Fatalf("movement %+v, want %+v", movement, want)
			}
			if _, ok := resolveMAUIInventoryMovement(item, companion, split, "nonposting"); ok {
				t.Fatal("resolved movement in a nonposting group")
			}
			split.ID++
			if _, ok := resolveMAUIInventoryMovement(item, companion, split, "posting_candidate"); ok {
				t.Fatal("resolved movement with a mismatched split ID")
			}
		})
	}
}

func inventoryItemTestFrame(payload []byte) []byte {
	row := make([]byte, 9+len(payload))
	copy(row, []byte{byte(len(row) - 1), 1, 0x80})
	binary.LittleEndian.PutUint32(row[3:], 910)
	row[7] = 3
	for offset, value := range payload {
		row[9+offset] = value ^ byte(offset)
	}
	return row
}
