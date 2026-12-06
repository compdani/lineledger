package backup

import (
	"bytes"
	"context"
	"encoding/binary"
	"slices"
	"testing"
)

func TestReadMAUIDirectoryPreview(t *testing.T) {
	customer := mauiDirectoryTestFrame(1, 11, 0x80, []byte("\x00\x02\x00Customer Co\x00\xff\xff"), 0)
	job := []byte("\x00\x00\x00\x10\x00\x00\x00\x02\x00Test Job\x00\x1a\x00\x0b\x00\x1c\x00\x10\x00\x00\x00\xff\xff")
	vendor := []byte("\x00\x00\x00\x01\x02\x00\x00\x02\x00Vendor Co\x00\xff\xff")
	payee := mauiDirectoryTestFrame(1, 14, 0x80, []byte("\x00\x00\x00\x03\x00\x00\x00\x02\x00Other Name\x00\xff\xff"), 0)
	employee := mauiDirectoryTestFrame(1, 15, 0x80, []byte("\x00\x00\x00\x02\x00\x00\x00\x02\x00Excluded Person\x00\xff\xff"), 0)
	class := mauiDirectoryTestFrame(4, 4, 0x80, []byte("\x00\x00\x00Consulting\x00\xff\xff"), 0)
	company := mauiTestCompany(customer, mauiDirectoryTestFrame(1, 12, 0x81, job[19:], 19),
		mauiDirectoryTestFrame(1, 13, 0x81, []byte{0x12, 0x34}, len(vendor)-1),
		mauiDirectoryTestFrame(1, 13, 0, vendor[:len(vendor)-1], 0),
		mauiDirectoryTestFrame(1, 13, 0x81, vendor[len(vendor)-1:], len(vendor)-1),
		mauiDirectoryTestFrame(1, 12, 0, job[:19], 0), payee, employee, class)
	_, discovery, err := ReadMAUIInspection(context.Background(), bytes.NewReader(company), int64(len(company)))
	if err != nil || discovery.Directory == nil {
		t.Fatalf("directory preview unavailable: %v", err)
	}
	want := []MAUIContactPreview{
		{ID: 11, Role: "customer", Name: "Customer Co"},
		{ID: 12, ParentID: 11, Role: "job", Name: "Customer Co:Test Job"},
		{ID: 13, Role: "vendor", Name: "Vendor Co"},
		{ID: 14, Role: "payee", Name: "Other Name"},
	}
	got := discovery.Directory
	if !slices.Equal(got.Contacts, want) || !slices.Equal(got.Classes, []MAUIClassPreview{{ID: 4, Name: "Consulting"}}) {
		t.Fatalf("directory = %+v", got)
	}
	if got.Totals["job"] != 1 || got.Totals["class"] != 1 || got.Totals["employee"] != 0 {
		t.Fatalf("unexpected totals: %v", got.Totals)
	}
}

func mauiDirectoryTestFrame(group uint16, id uint32, flag byte, decoded []byte, offset int) []byte {
	row := make([]byte, 9+len(decoded))
	row[0], row[1], row[2] = byte(len(row)-1), 1, flag
	binary.LittleEndian.PutUint32(row[3:], id)
	binary.LittleEndian.PutUint16(row[7:], group)
	for i, b := range decoded {
		row[9+i] = b ^ byte(i+offset)
	}
	return row
}
