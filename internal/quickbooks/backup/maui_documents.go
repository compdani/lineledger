package backup

import (
	"bytes"
	"encoding/binary"
	"strconv"
)

// mauiDocumentHeader joins a primary tag 0x08 frame to a validated tag 0x31
// group by GroupID and Date. JournalNumber comes from the primary frame, while
// group IDs also identify split chains and application endpoints.
type mauiDocumentHeader struct {
	GroupID       uint32
	JournalNumber uint32
	Date          uint32
}

func (h mauiDocumentHeader) journalKey() string {
	return strconv.FormatUint(uint64(h.JournalNumber), 10)
}

// decodeMAUIDocumentHeader recognizes the complete primary frame. Other
// tag 0x08 frames can have the same group ID. Before using journalKey, callers
// must ensure a unique header per group, a unique number in the source, and
// agreement with the validated group's date.
//
// The group ID is stored at raw offset 3. The XOR payload starts at offset 11
// with a zero marker byte, followed by the tagged fields. Field 0 carries the
// four-byte Journal number. Fields 1 and 2 are required and vary, and neither
// has a verified meaning. Field 3 carries the four-byte posting date.
func decodeMAUIDocumentHeader(row []byte) (mauiDocumentHeader, bool) {
	const payloadOffset = 11
	var prefix [25]byte
	if len(row) < payloadOffset+len(prefix)+2 || len(row) != int(row[0])+1 ||
		row[1] != 0x08 || row[2] != 0x80 ||
		!bytes.Equal(row[7:payloadOffset], []byte{0, 0, 0, 0}) {
		return mauiDocumentHeader{}, false
	}
	payload := row[payloadOffset:]
	for i := range prefix {
		prefix[i] = payload[i] ^ (0x80 | byte(i&0x7f))
	}
	if prefix[0] != 0 || binary.LittleEndian.Uint16(prefix[1:]) != 0 ||
		binary.LittleEndian.Uint16(prefix[7:]) != 1 ||
		binary.LittleEndian.Uint16(prefix[13:]) != 2 ||
		binary.LittleEndian.Uint16(prefix[19:]) != 3 {
		return mauiDocumentHeader{}, false
	}
	for i := len(payload) - 2; i < len(payload); i++ {
		if payload[i]^(0x80|byte(i&0x7f)) != 0xff {
			return mauiDocumentHeader{}, false
		}
	}
	header := mauiDocumentHeader{
		GroupID:       binary.LittleEndian.Uint32(row[3:]),
		JournalNumber: binary.LittleEndian.Uint32(prefix[3:]),
		Date:          binary.LittleEndian.Uint32(prefix[21:]),
	}
	if _, ok := mauiDate(header.Date); !ok || header.GroupID == 0 || header.JournalNumber == 0 {
		return mauiDocumentHeader{}, false
	}
	return header, true
}

type mauiDocumentKind uint16

const (
	mauiDocumentCreditCardCharge    mauiDocumentKind = 0x01
	mauiDocumentDeposit             mauiDocumentKind = 0x02
	mauiDocumentCheck               mauiDocumentKind = 0x03
	mauiDocumentInvoice             mauiDocumentKind = 0x04
	mauiDocumentSalesReceipt        mauiDocumentKind = 0x05
	mauiDocumentPayment             mauiDocumentKind = 0x07
	mauiDocumentGeneralJournal      mauiDocumentKind = 0x08
	mauiDocumentBill                mauiDocumentKind = 0x09
	mauiDocumentCreditCardCredit    mauiDocumentKind = 0x0b
	mauiDocumentVendorCredit        mauiDocumentKind = 0x0c
	mauiDocumentBillPaymentCheck    mauiDocumentKind = 0x0e
	mauiDocumentSalesTaxPayment     mauiDocumentKind = 0x10
	mauiDocumentInventoryAdjustment mauiDocumentKind = 0x12
	mauiDocumentItemReceipt         mauiDocumentKind = 0x13
	mauiDocumentPaycheck            mauiDocumentKind = 0x14
	mauiDocumentLiabilityCheck      mauiDocumentKind = 0x15
	mauiDocumentFundsTransfer       mauiDocumentKind = 0x1a
)

// decodeMAUIDocumentKind takes the decoded, tag-aligned suffix of a validated
// tag 0x31 head split, starting at the first field after field 0x10. The caller
// must establish that the split heads the group (split ID = group ID + 1).
// Fields 0x11 and 0x12 each carry two bytes. Either may be absent, including a
// suffix that starts at field 0x12. Field 0x13 then carries the two-byte kind.
// An unfamiliar kind is returned as its raw code. The shared split scanner
// accepts a head whose first field above 0x10 is 0x11, 0x12, or 0x13.
func decodeMAUIDocumentKind(fields []byte) (mauiDocumentKind, bool) {
	for _, optional := range [...]uint16{0x11, 0x12} {
		if len(fields) >= 4 && binary.LittleEndian.Uint16(fields) == optional {
			fields = fields[4:]
		}
	}
	if len(fields) < 4 || binary.LittleEndian.Uint16(fields) != 0x13 {
		return 0, false
	}
	return mauiDocumentKind(binary.LittleEndian.Uint16(fields[2:])), true
}

// journalType returns the labels verified against the Journal workbook.
// Callers must handle an empty label for kinds without a verified spelling.
func (kind mauiDocumentKind) journalType() string {
	switch kind {
	case mauiDocumentCreditCardCharge:
		return "Credit Card Charge"
	case mauiDocumentDeposit:
		return "Deposit"
	case mauiDocumentCheck:
		return "Check"
	case mauiDocumentInvoice:
		return "Invoice"
	case mauiDocumentPayment:
		return "Payment"
	case mauiDocumentGeneralJournal:
		return "General Journal"
	case mauiDocumentCreditCardCredit:
		return "Credit Card Credit"
	case mauiDocumentBill:
		return "Bill"
	case mauiDocumentBillPaymentCheck:
		return "Bill Pmt -Check"
	case mauiDocumentSalesTaxPayment:
		return "Sales Tax Payment"
	case mauiDocumentItemReceipt:
		return "Item Receipt"
	case mauiDocumentPaycheck:
		return "Paycheck"
	case mauiDocumentLiabilityCheck:
		return "Liability Check"
	case mauiDocumentFundsTransfer:
		return "Funds Transfer"
	default:
		return ""
	}
}

// settlement reads bit 0x04 of the four-byte, little-endian field 0x03 on a
// validated head split. For invoices and bills it means the snapshot has no
// remaining positive balance. Partial invoices keep the bit clear. The same
// bit is set on other kinds, including every payment and bill payment, so
// those kinds stay unknown. Amount outstanding still comes from applications.
func (kind mauiDocumentKind) settlement(headFlags uint32) (settled, known bool) {
	if kind != mauiDocumentInvoice && kind != mauiDocumentBill {
		return false, false
	}
	return headFlags&0x04 != 0, true
}
