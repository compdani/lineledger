package backup

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDecodeMAUIDocumentHeader(t *testing.T) {
	const date = uint32(2024<<16 | 2<<8 | 29)
	payload := make([]byte, 145)
	binary.LittleEndian.PutUint32(payload[3:], 91002)
	binary.LittleEndian.PutUint16(payload[7:], 1)
	binary.LittleEndian.PutUint16(payload[13:], 2)
	binary.LittleEndian.PutUint16(payload[19:], 3)
	binary.LittleEndian.PutUint32(payload[21:], date)
	copy(payload[len(payload)-2:], []byte{0xff, 0xff})

	frame := make([]byte, 11+len(payload))
	frame[0], frame[1], frame[2] = byte(len(frame)-1), 0x08, 0x80
	binary.LittleEndian.PutUint32(frame[3:], 62)
	for i, value := range payload {
		frame[11+i] = value ^ (0x80 | byte(i&0x7f))
	}

	want := mauiDocumentHeader{GroupID: 62, JournalNumber: 91002, Date: date}
	got, ok := decodeMAUIDocumentHeader(frame)
	if !ok || got != want || got.journalKey() != "91002" {
		t.Fatalf("header = %#v, %t, want %#v", got, ok, want)
	}

	for _, test := range []struct {
		name string
		edit func([]byte)
	}{
		{"length marker", func(row []byte) { row[0]-- }},
		{"wrong tag", func(row []byte) { row[1]++ }},
		{"fragment flag", func(row []byte) { row[2] = 0 }},
		{"zero group", func(row []byte) { clear(row[3:7]) }},
		{"continuation payload", func(row []byte) { row[11] ^= 1 }},
		{"zero journal number", func(row []byte) {
			copy(row[14:18], []byte{0x83, 0x84, 0x85, 0x86})
		}},
		{"missing date tag", func(row []byte) { row[30] ^= 1 }},
		{"invalid date", func(row []byte) { row[32] ^= 29 }},
		{"missing terminator", func(row []byte) { row[len(row)-1] ^= 1 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			row := bytes.Clone(frame)
			test.edit(row)
			if _, ok := decodeMAUIDocumentHeader(row); ok {
				t.Fatal("accepted invalid document frame")
			}
		})
	}
	for length := range len(frame) {
		if _, ok := decodeMAUIDocumentHeader(frame[:length]); ok {
			t.Fatalf("accepted frame truncated to %d bytes", length)
		}
	}
}

func TestDecodeMAUIDocumentKind(t *testing.T) {
	for _, test := range []struct {
		fields []byte
		want   mauiDocumentKind
		ok     bool
	}{
		{[]byte{0x13, 0, 4, 0}, mauiDocumentInvoice, true},
		{[]byte{0x11, 0, 0x13, 0, 0x13, 0, 9, 0}, mauiDocumentBill, true},
		{[]byte{0x11, 0, 9, 0, 0x12, 0, 2, 0, 0x13, 0, 7, 0}, mauiDocumentPayment, true},
		{[]byte{0x12, 0, 1, 0, 0x13, 0, 5, 0}, mauiDocumentSalesReceipt, true},
		{[]byte{0x13, 0, 0xab, 0xcd}, 0xcdab, true},
		{[]byte{0x11, 0, 0x13, 0}, 0, false},
		{[]byte{0x13, 0, 4}, 0, false},
		{[]byte{0x14, 0, 0, 0, 0x13, 0, 4, 0}, 0, false},
		{nil, 0, false},
	} {
		got, ok := decodeMAUIDocumentKind(test.fields)
		if got != test.want || ok != test.ok {
			t.Errorf("kind(% x) = (%#02x, %t), want (%#02x, %t)", test.fields, got, ok, test.want, test.ok)
		}
	}
}

func TestMAUIDocumentJournalLabelsAndSettlement(t *testing.T) {
	labels := map[mauiDocumentKind]string{
		0x01: "Credit Card Charge",
		0x02: "Deposit",
		0x03: "Check",
		0x04: "Invoice",
		0x07: "Payment",
		0x08: "General Journal", // Verified against the DREIA Journal report.
		0x09: "Bill",
		0x0b: "Credit Card Credit",
		0x0e: "Bill Pmt -Check",
		0x10: "Sales Tax Payment",
		0x13: "Item Receipt",
		0x14: "Paycheck",
		0x15: "Liability Check",
		0x1a: "Funds Transfer",
	}
	for kind, label := range labels {
		if got := kind.journalType(); got != label {
			t.Errorf("kind %#02x label = %q, want %q", kind, got, label)
		}
	}
	// Sales receipt and inventory adjustment are named from the inventory report.
	// Vendor credit is the one AP credit document. None of the three appears in
	// the Journal workbook, so none has a Journal spelling.
	for _, kind := range []mauiDocumentKind{mauiDocumentSalesReceipt, mauiDocumentVendorCredit, mauiDocumentInventoryAdjustment, 0xffff} {
		if got := kind.journalType(); got != "" {
			t.Errorf("kind %#02x has no Journal spelling, got %q", kind, got)
		}
	}
	for _, kind := range []mauiDocumentKind{mauiDocumentInvoice, mauiDocumentBill} {
		if settled, known := kind.settlement(0x12345670); settled || !known {
			t.Errorf("kind %#02x should be open", kind)
		}
		if settled, known := kind.settlement(0x12345674); !settled || !known {
			t.Errorf("kind %#02x should be settled", kind)
		}
	}
	if settled, known := mauiDocumentCheck.settlement(0x04); settled || known {
		t.Error("check settlement should be unknown")
	}
}
