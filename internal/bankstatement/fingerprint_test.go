package bankstatement

import (
	"crypto/sha1"
	"encoding/hex"
	"testing"
)

func sha1Hex(s string) string {
	sum := sha1.Sum([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestNormalizeDescriptionParity(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"  PAYROLL   DEPOSIT\t\n ", "payroll deposit"},
		{"Coffee\r\n  Shop", "coffee shop"},
		{"   ", ""},
		{"HYDRO BILL PYMT", "hydro bill pymt"},
		// Preserves PHP strtolower ASCII byte-stability for accented UTF-8 bytes.
		{"CAFÉ  MONTREAL", "cafÉ montreal"},
	}

	for _, tc := range cases {
		if got := NormalizeDescription(tc.in); got != tc.want {
			t.Errorf("NormalizeDescription(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestFingerprintFITIDDominanceAndFallback(t *testing.T) {
	// FITID dominates the hash even if description, date, or amount changes.
	wantFitid := sha1Hex("42|fitid|FIT-9")
	fp1 := Fingerprint(42, "2026-01-05", 200000, "PAYROLL", "FIT-9")
	fp2 := Fingerprint(42, "2026-01-06", 200000, "PAYROLL DEPOSIT renamed", "FIT-9")
	if fp1 != wantFitid {
		t.Fatalf("FITID fingerprint = %s, want %s", fp1, wantFitid)
	}
	if fp1 != fp2 {
		t.Fatalf("FITID fingerprint changed on description/date rename: %s vs %s", fp1, fp2)
	}

	// Different account ID must isolate fingerprints across accounts.
	fpOtherAcct := Fingerprint(43, "2026-01-05", 200000, "PAYROLL", "FIT-9")
	if fpOtherAcct == fp1 {
		t.Fatal("different accounts must produce different FITID fingerprints")
	}

	// Without FITID, hash uses accountId|isoDate|amountCents|normalizedDescription.
	wantFallback := sha1Hex("42|2026-01-05|200000|payroll deposit")
	fpFallback1 := Fingerprint(42, "2026-01-05", 200000, "  PAYROLL   DEPOSIT ", "")
	fpFallback2 := FingerprintTransaction(42, ParsedTransaction{
		Date:        "2026-01-05",
		AmountCents: 200000,
		Description: "payroll\tdeposit",
	})
	if fpFallback1 != wantFallback || fpFallback2 != wantFallback {
		t.Fatalf("fallback fingerprints = (%s, %s), want %s", fpFallback1, fpFallback2, wantFallback)
	}
}

func TestHeaderSignatureParity(t *testing.T) {
	want := sha1Hex("date|description|amount|balance")
	sig1 := HeaderSignature([]string{"Date", "Description", "Amount", "Balance"})
	sig2 := HeaderSignature([]string{"  DATE ", "description", " Amount ", "BALANCE"})
	if sig1 != want || sig2 != want {
		t.Fatalf("HeaderSignature = (%s, %s), want %s", sig1, sig2, want)
	}
}
