package bankstatement

import (
	"errors"
	"testing"
)

func TestParseAmountExactCentsAndSignRules(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		sep     string
		want    int64
		wantOK  bool
		wantErr error
	}{
		{name: "blank", raw: "   ", sep: ".", wantOK: false},
		{name: "simple positive", raw: "2000.00", sep: ".", want: 200000, wantOK: true},
		{name: "thousands comma", raw: "1,234.56", sep: ".", want: 123456, wantOK: true},
		{name: "currency and space", raw: "$1 234.56", sep: ".", want: 123456, wantOK: true},
		{name: "CA dollar prefix", raw: "CA$99.95", sep: ".", want: 9995, wantOK: true},
		{name: "negative hyphen", raw: "-4.50", sep: ".", want: -450, wantOK: true},
		{name: "unicode minus", raw: "−1500.00", sep: ".", want: -150000, wantOK: true},
		{name: "accounting parens", raw: "(45.00)", sep: ".", want: -4500, wantOK: true},
		{name: "accounting parens with currency", raw: "($1,234.56)", sep: ".", want: -123456, wantOK: true},
		{name: "CR suffix", raw: "45.00 CR", sep: ".", want: 4500, wantOK: true},
		{name: "DR suffix", raw: "45.00 DR", sep: ".", want: -4500, wantOK: true},
		{name: "DEBIT word", raw: "DEBIT 12.34", sep: ".", want: -1234, wantOK: true},
		{name: "CREDIT word", raw: "CREDIT 12.34", sep: ".", want: 1234, wantOK: true},
		{name: "EU decimal comma", raw: "1.234,56", sep: ",", want: 123456, wantOK: true},
		{name: "EU negative parens", raw: "(15,25)", sep: ",", want: -1525, wantOK: true},
		{name: "whole dollars", raw: "100", sep: ".", want: 10000, wantOK: true},
		{name: "leading dot cents", raw: ".50", sep: ".", want: 50, wantOK: true},
		{name: "zero", raw: "0.00", sep: ".", want: 0, wantOK: true},
		{name: "negative zero normalizes to zero", raw: "-0.00", sep: ".", want: 0, wantOK: true},
		{name: "float64 trap 19.99", raw: "19.99", sep: ".", want: 1999, wantOK: true},
		{name: "float64 trap 0.14", raw: "0.14", sep: ".", want: 14, wantOK: true},
		{name: "float64 trap 100.05", raw: "100.05", sep: ".", want: 10005, wantOK: true},
		{name: "half away from zero positive", raw: "12.345", sep: ".", want: 1235, wantOK: true},
		{name: "half away from zero negative", raw: "-12.345", sep: ".", want: -1235, wantOK: true},
		{name: "round down below half", raw: "12.344", sep: ".", want: 1234, wantOK: true},
		{name: "exact MaxSafeCents", raw: "90071992547409.91", sep: ".", want: MaxSafeCents, wantOK: true},
		{name: "exact negative MaxSafeCents", raw: "-90071992547409.91", sep: ".", want: -MaxSafeCents, wantOK: true},
		{name: "overflow MaxSafeCents+1", raw: "90071992547409.92", sep: ".", wantErr: ErrAmountRange},
		{name: "non-numeric text", raw: "opening balance", sep: ".", wantErr: ErrInvalidAmount},
		{name: "multiple dots", raw: "12.34.56", sep: ".", wantErr: ErrInvalidAmount},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok, err := ParseAmount(tc.raw, tc.sep)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("ParseAmount(%q, %q) err = %v, want %v", tc.raw, tc.sep, err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseAmount(%q, %q) unexpected err: %v", tc.raw, tc.sep, err)
			}
			if ok != tc.wantOK || got != tc.want {
				t.Fatalf("ParseAmount(%q, %q) = (%d, %v), want (%d, %v)", tc.raw, tc.sep, got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestGuessDateFormatAndAmbiguity(t *testing.T) {
	cases := []struct {
		name      string
		samples   []string
		wantFmt   string
		ambiguous bool
	}{
		{name: "empty defaults to ISO", samples: nil, wantFmt: "Y-m-d", ambiguous: false},
		{name: "ISO Y-m-d", samples: []string{"2026-01-03", "2026-01-05"}, wantFmt: "Y-m-d", ambiguous: false},
		{name: "slash Y/m/d", samples: []string{"2026/01/03", "2026/01/15"}, wantFmt: "Y/m/d", ambiguous: false},
		{name: "named month d M Y", samples: []string{"05 Jan 2026", "18 Feb 2026"}, wantFmt: "d M Y", ambiguous: false},
		{name: "named month M d, Y", samples: []string{"Jan 05, 2026", "Feb 18, 2026"}, wantFmt: "M d, Y", ambiguous: false},
		{name: "ambiguous m/d/Y vs d/m/Y", samples: []string{"01/03/2026", "01/05/2026", "01/06/2026"}, wantFmt: "m/d/Y", ambiguous: true},
		{name: "disambiguated US m/d/Y", samples: []string{"01/03/2026", "01/25/2026"}, wantFmt: "m/d/Y", ambiguous: false},
		{name: "disambiguated EU d/m/Y", samples: []string{"15/01/2026", "03/02/2026"}, wantFmt: "d/m/Y", ambiguous: false},
		{name: "EU dot d.m.Y", samples: []string{"15.01.2026", "20.01.2026"}, wantFmt: "d.m.Y", ambiguous: false},
		{name: "compact Ymd", samples: []string{"20260103", "20260115"}, wantFmt: "Ymd", ambiguous: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := GuessDateFormat(tc.samples)
			if got.Format != tc.wantFmt || got.Ambiguous != tc.ambiguous {
				t.Fatalf("GuessDateFormat(%v) = %+v, want {Format:%q Ambiguous:%v}", tc.samples, got, tc.wantFmt, tc.ambiguous)
			}
		})
	}
}

func TestParseDateAndParseOFXDate(t *testing.T) {
	if got, ok := ParseDate("1/5/2026", "m/d/Y"); !ok || got != "2026-01-05" {
		t.Fatalf("ParseDate(1/5/2026, m/d/Y) = (%q, %v), want (2026-01-05, true)", got, ok)
	}
	if got, ok := ParseDate("1/5/2026", "d/m/Y"); !ok || got != "2026-05-01" {
		t.Fatalf("ParseDate(1/5/2026, d/m/Y) = (%q, %v), want (2026-05-01, true)", got, ok)
	}
	// Do not silently flip an explicit d/m/Y format into m/d/Y on invalid month 20.
	if got, ok := ParseDate("05/20/2026", "d/m/Y"); ok {
		t.Fatalf("ParseDate(05/20/2026, d/m/Y) unexpectedly parsed as %q", got)
	}
	if _, ok := ParseDate("2026-02-30", "Y-m-d"); ok {
		t.Fatal("ParseDate should reject impossible calendar date 2026-02-30")
	}
	if _, ok := ParseDate("not a date", "Y-m-d"); ok {
		t.Fatal("ParseDate should reject non-date string")
	}

	ofxDates := []struct {
		raw  string
		want string
		ok   bool
	}{
		{"20260105", "2026-01-05", true},
		{"20260105120000", "2026-01-05", true},
		{"20260105120000.000[-5:EST]", "2026-01-05", true},
		{"20240229", "2024-02-29", true},
		{"20260229", "", false}, // non-leap year
		{"20261301", "", false}, // month 13
		{"202601", "", false},   // too short
	}
	for _, tc := range ofxDates {
		got, ok := ParseOFXDate(tc.raw)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseOFXDate(%q) = (%q, %v), want (%q, %v)", tc.raw, got, ok, tc.want, tc.ok)
		}
	}
}
