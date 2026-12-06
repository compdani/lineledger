package backup

import (
	"bytes"
	"encoding/binary"
	"strings"

	"golang.org/x/text/encoding/charmap"
)

// MAUIListPreviewLimit caps retained records per supported list.
const MAUIListPreviewLimit = 50

// MAUIFamilyCount reports only records matching a known frame and terminator.
type MAUIFamilyCount struct {
	Group   uint16 `json:"group"`
	Records int    `json:"records"`
}

// MAUIListPreview contains source fields for review. It does not supply
// destination payment classifications, accounting links, or active status.
type MAUIListPreview struct {
	Terms          []MAUITermPreview          `json:"terms,omitempty"`
	PaymentMethods []MAUIPaymentMethodPreview `json:"payment_methods,omitempty"`
}

type MAUITermPreview struct {
	ID              uint32 `json:"id"`
	Name            string `json:"name"`
	DueDays         uint16 `json:"due_days"`
	DiscountPercent uint16 `json:"discount_percent,omitempty"`
	DiscountDays    uint16 `json:"discount_days,omitempty"`
}

type MAUIPaymentMethodPreview struct {
	ID   uint32 `json:"id"`
	Name string `json:"name"`
}

func mauiListName(payload []byte) (string, []byte) {
	if len(payload) < 6 || !bytes.Equal(payload[:3], []byte{0, 0, 0}) {
		return "", nil
	}
	fields := payload[3 : len(payload)-2]
	end := bytes.IndexByte(fields, 0)
	if end <= 0 {
		return "", nil
	}
	for _, b := range fields[:end] {
		if b < 0x20 || b == 0x7f {
			return "", nil
		}
	}
	name := mauiText(fields[:end])
	return strings.TrimSpace(name), fields[end+1:]
}

func mauiTermPreview(id uint32, payload []byte) (MAUITermPreview, bool) {
	name, fields := mauiListName(payload)
	term := MAUITermPreview{ID: id, Name: name}
	if id == 0 || name == "" {
		return term, false
	}
	// Groups seen in both Sample Service backups use field 6 value 5 for
	// standard day-count terms. Keep unfamiliar layouts and fractional rates
	// in the candidate count pending a native export to verify their meaning.
	var prior, layout uint16
	var dueDaysPresent bool
	for len(fields) >= 4 {
		tag := binary.LittleEndian.Uint16(fields)
		if tag <= prior {
			return term, false
		}
		prior = tag
		value := binary.LittleEndian.Uint16(fields[2:])
		fields = fields[4:]
		switch tag {
		case 2:
			term.DueDays = value
			dueDaysPresent = true
		case 3:
			if value != 0 || len(fields) < 4 || binary.LittleEndian.Uint16(fields[2:]) != 0 {
				return term, false
			}
			term.DiscountPercent = binary.LittleEndian.Uint16(fields)
			fields = fields[4:]
		case 4:
			term.DiscountDays = value
		case 6:
			layout = value
		default:
			return term, false
		}
	}
	// Only the observed receipt term corroborates an omitted due-day field.
	return term, len(fields) == 0 && layout == 5 && (dueDaysPresent || strings.EqualFold(name, "Due on Receipt")) && term.DiscountPercent <= 100 &&
		(term.DiscountPercent != 0 || term.DiscountDays == 0) && term.DiscountDays <= term.DueDays
}

// mauiText decodes a Windows-1252 field. The decoder never fails on single
// bytes, so the error is not returned.
func mauiText(b []byte) string {
	text, _ := charmap.Windows1252.NewDecoder().Bytes(b)
	return string(text)
}
