package bankstatement

import (
	"bytes"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagerFormatDispatchAndUnsupportedSlices(t *testing.T) {
	mgr := NewDefaultManager()

	for _, supported := range []Format{FormatCSV, FormatXLSX, FormatOFX, FormatQFX, FormatQBO, FormatPDF} {
		if _, err := mgr.For(supported); err != nil {
			t.Errorf("Manager.For(%s) unexpected err: %v", supported, err)
		}
	}

	// Unknown format labels are rejected at the format level. PDF and legacy
	// binary .xls are payload-level errors handled by their parsers.
	for _, unsupported := range []Format{Format("unknown")} {
		if _, err := mgr.For(unsupported); !errors.Is(err, ErrUnsupportedFormat) {
			t.Errorf("Manager.For(%s) err = %v, want ErrUnsupportedFormat", unsupported, err)
		}
		if _, err := mgr.Sniff(strings.NewReader("data"), unsupported); !errors.Is(err, ErrUnsupportedFormat) {
			t.Errorf("Manager.Sniff(%s) err = %v, want ErrUnsupportedFormat", unsupported, err)
		}
		if _, err := mgr.Parse(strings.NewReader("data"), unsupported, ParseOptions{}); !errors.Is(err, ErrUnsupportedFormat) {
			t.Errorf("Manager.Parse(%s) err = %v, want ErrUnsupportedFormat", unsupported, err)
		}
	}

	if _, err := mgr.Parse(nil, FormatCSV, ParseOptions{}); !errors.Is(err, ErrNilReader) {
		t.Errorf("Manager.Parse(nil) err = %v, want ErrNilReader", err)
	}
}

func TestMetadataExtractorParity(t *testing.T) {
	extractor := NewMetadataExtractor(nil)

	// Extracts closing balance, period, currency, and institution fields from OFX/QBO.
	ofxMeta := extractor.ExtractFile(filepath.Join("testdata", "bank_sgml.ofx"), FormatOFX)
	if ofxMeta.BeginDate != "2026-01-01" || ofxMeta.EndDate != "2026-01-31" ||
		ofxMeta.EndBalanceCents == nil || *ofxMeta.EndBalanceCents != 187550 ||
		ofxMeta.Currency != "CAD" || ofxMeta.BankID != "900" {
		t.Fatalf("unexpected OFX metadata: %+v", ofxMeta)
	}

	qboMeta := extractor.ExtractFile(filepath.Join("testdata", "webconnect.qbo"), FormatQBO)
	if qboMeta.EndBalanceCents == nil || *qboMeta.EndBalanceCents != 1245025 || qboMeta.IntuitBID != "2430" {
		t.Fatalf("unexpected QBO metadata: %+v", qboMeta)
	}

	// Tabular formats (CSV/XLSX), an unreadable PDF, nonexistent files, and
	// unreadable OFX gracefully return blank metadata (matches ReconcileAutofillTest).
	csvMeta := extractor.ExtractFile(filepath.Join("testdata", "single_signed.csv"), FormatCSV)
	if csvMeta != (StatementMetadata{}) {
		t.Fatalf("expected blank metadata for CSV, got %+v", csvMeta)
	}
	xlsxBook, err := buildWorkbook(false, []xlsxSheet{singleSignedXLSXSheet()})
	if err != nil {
		t.Fatalf("build xlsx: %v", err)
	}
	xlsxMeta := extractor.Extract(bytes.NewReader(xlsxBook), FormatXLSX)
	if xlsxMeta != (StatementMetadata{}) {
		t.Fatalf("expected blank metadata for XLSX, got %+v", xlsxMeta)
	}
	pdfMeta := extractor.Extract(strings.NewReader("%PDF-1.7"), FormatPDF)
	if pdfMeta != (StatementMetadata{}) {
		t.Fatalf("expected blank metadata for an unreadable PDF, got %+v", pdfMeta)
	}
	missingMeta := extractor.ExtractFile("/nonexistent/path.ofx", FormatOFX)
	if missingMeta != (StatementMetadata{}) {
		t.Fatalf("expected blank metadata for nonexistent file, got %+v", missingMeta)
	}
	unreadableMeta := extractor.Extract(strings.NewReader("not really ofx"), FormatOFX)
	if unreadableMeta != (StatementMetadata{}) {
		t.Fatalf("expected blank metadata for unreadable OFX, got %+v", unreadableMeta)
	}
}
