package reporting

import (
	"bytes"
	"testing"
)

func TestChequeCalibrationMovesTheRenderedCheque(t *testing.T) {
	doc := DocumentPDF{Company: "Juniper Co", Title: "Cheque", Number: "9001"}
	doc.Cheque = true
	doc.Recipient = "Pat Employee"
	doc.Date = "2026-04-30"
	doc.AddTotal("Total", 50000)
	var base bytes.Buffer
	if err := PrintDocumentPDF(&base, doc); err != nil {
		t.Fatal(err)
	}
	doc.ChequeOffsetX = 12
	doc.ChequeOffsetY = -6
	var shifted bytes.Buffer
	if err := PrintDocumentPDF(&shifted, doc); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(base.Bytes(), shifted.Bytes()) {
		t.Fatal("cheque offsets did not change the rendered PDF")
	}
}
