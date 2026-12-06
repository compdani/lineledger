package bankstatement

import (
	"slices"
	"testing"
)

func TestFormatMetadataAndCapabilities(t *testing.T) {
	cases := []struct {
		format        Format
		label         string
		needsMapping  bool
		isOFXFamily   bool
		hasStableIDs  bool
		isSelfDescrib bool
		sniffAliases  []string
	}{
		{FormatCSV, "CSV", true, false, false, false, []string{"txt"}},
		{FormatXLSX, "Excel", true, false, false, false, nil},
		{FormatOFX, "OFX", false, true, true, true, []string{"txt", "xml"}},
		{FormatQFX, "QFX (Quicken)", false, true, true, true, []string{"txt", "xml"}},
		{FormatQBO, "QBO (QuickBooks)", false, true, true, true, []string{"txt", "xml"}},
		{FormatPDF, "PDF", false, false, false, true, nil},
	}

	for _, tc := range cases {
		if !tc.format.Valid() {
			t.Errorf("%q should be valid", tc.format)
		}
		if got := tc.format.Label(); got != tc.label {
			t.Errorf("%s.Label() = %q, want %q", tc.format, got, tc.label)
		}
		if got := tc.format.NeedsColumnMapping(); got != tc.needsMapping {
			t.Errorf("%s.NeedsColumnMapping() = %v, want %v", tc.format, got, tc.needsMapping)
		}
		if got := tc.format.IsOFXFamily(); got != tc.isOFXFamily {
			t.Errorf("%s.IsOFXFamily() = %v, want %v", tc.format, got, tc.isOFXFamily)
		}
		if got := tc.format.HasStableTransactionIDs(); got != tc.hasStableIDs {
			t.Errorf("%s.HasStableTransactionIDs() = %v, want %v", tc.format, got, tc.hasStableIDs)
		}
		if got := tc.format.IsSelfDescribing(); got != tc.isSelfDescrib {
			t.Errorf("%s.IsSelfDescribing() = %v, want %v", tc.format, got, tc.isSelfDescrib)
		}
		if got := tc.format.ContentSniffAliases(); !slices.Equal(got, tc.sniffAliases) {
			t.Errorf("%s.ContentSniffAliases() = %v, want %v", tc.format, got, tc.sniffAliases)
		}
	}

	if Format("unknown").Valid() {
		t.Error("unknown format should not be valid")
	}
}

func TestFormatFromExtensionAndUploadAllowlist(t *testing.T) {
	extCases := []struct {
		ext  string
		want Format
		ok   bool
	}{
		{"csv", FormatCSV, true},
		{".CSV", FormatCSV, true},
		{" txt ", FormatCSV, true},
		{"xlsx", FormatXLSX, true},
		{".xls", FormatXLSX, true},
		{"ofx", FormatOFX, true},
		{"QFX", FormatQFX, true},
		{".qbo", FormatQBO, true},
		{"pdf", FormatPDF, true},
		{"json", "", false},
		{"", "", false},
	}

	for _, tc := range extCases {
		got, ok := FormatFromExtension(tc.ext)
		if ok != tc.ok || got != tc.want {
			t.Errorf("FormatFromExtension(%q) = (%q, %v), want (%q, %v)", tc.ext, got, ok, tc.want, tc.ok)
		}
	}

	if got, ok := FormatFromFilename("january-2026.QBO"); !ok || got != FormatQBO {
		t.Errorf("FormatFromFilename(january-2026.QBO) = (%q, %v), want (qbo, true)", got, ok)
	}
	if _, ok := FormatFromFilename("noextension"); ok {
		t.Error("FormatFromFilename(noextension) should fail")
	}

	// Upload allowlist matches config/banking.php (rejects .txt even though
	// FormatFromExtension recognises txt as CSV).
	for _, allowed := range []string{"csv", "xlsx", "xls", "ofx", "qfx", "qbo", "pdf", ".QBO"} {
		if !IsAllowedUploadExtension(allowed) {
			t.Errorf("IsAllowedUploadExtension(%q) = false, want true", allowed)
		}
	}
	for _, rejected := range []string{"txt", ".txt", "xml", "exe", ""} {
		if IsAllowedUploadExtension(rejected) {
			t.Errorf("IsAllowedUploadExtension(%q) = true, want false", rejected)
		}
	}
}
