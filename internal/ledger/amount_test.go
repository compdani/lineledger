package ledger

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

func TestParseCents(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  Cents
		err   error
	}{
		{"9007199254740991", Cents(MaxSafeCents), nil},
		{"-9007199254740991", -Cents(MaxSafeCents), nil},
		{"9007199254740993", 0, ErrAmountRange},
		{"-9223372036854775809", 0, ErrAmountRange},
		{"0", 0, nil},
		{"0.0", 0, ErrInvalidAmount},
		{"1e2", 0, ErrInvalidAmount},
		{"+1", 0, ErrInvalidAmount},
		{"01", 0, ErrInvalidAmount},
	} {
		t.Run(tc.input, func(t *testing.T) {
			got, err := ParseCents(json.Number(tc.input))
			if got != tc.want || !errors.Is(err, tc.err) {
				t.Fatalf("ParseCents(%s) = %d, %v, want %d, %v", tc.input, got, err, tc.want, tc.err)
			}
		})
	}
}

func TestCentsFromRecord(t *testing.T) {
	for _, tc := range []struct {
		input float64
		want  Cents
		err   error
	}{
		{float64(MaxSafeCents), Cents(MaxSafeCents), nil},
		{-float64(MaxSafeCents), -Cents(MaxSafeCents), nil},
		{float64(MaxSafeCents + 1), 0, ErrAmountRange},
		{math.Inf(-1), 0, ErrAmountRange},
		{math.NaN(), 0, ErrInvalidAmount},
		{3.5, 0, ErrInvalidAmount},
	} {
		got, err := CentsFromRecord(tc.input)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("CentsFromRecord(%v) = %d, %v, want %d, %v", tc.input, got, err, tc.want, tc.err)
		}
	}
}

func TestCheckedCentsAddition(t *testing.T) {
	max := Cents(MaxSafeCents)
	for _, tc := range []struct {
		left, right Cents
		want        Cents
		err         error
	}{
		{max - 1, 1, max, nil},
		{max, -max, 0, nil},
		{max, 1, 0, ErrAmountRange},
		{-max, -1, 0, ErrAmountRange},
		{max + 1, -1, 0, ErrAmountRange},
	} {
		got, err := tc.left.Add(tc.right)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%d + %d = %d, %v, want %d, %v", tc.left, tc.right, got, err, tc.want, tc.err)
		}
	}
}

func TestExactDecimalMultiplication(t *testing.T) {
	for _, tc := range []struct {
		amount Cents
		scale  string
		mode   RoundingMode
		want   Cents
		err    error
	}{
		{5, "0.1", RoundHalfAwayFromZero, 1, nil},
		{-5, "0.1", RoundHalfAwayFromZero, -1, nil},
		{-5, "0.1", RoundTowardZero, 0, nil},
		{50_000_000, "0.00000001", RoundHalfAwayFromZero, 1, nil},
		{50_000_000, "0.000000009999999999", RoundHalfAwayFromZero, 0, nil},
		{Cents(MaxSafeCents), "1.00000000", RoundHalfAwayFromZero, Cents(MaxSafeCents), nil},
		{Cents(MaxSafeCents), "1.00000001", RoundHalfAwayFromZero, 0, ErrAmountRange},
		{Cents(MaxSafeCents), "10000000000000", RoundHalfAwayFromZero, 0, ErrAmountRange},
		{1, "1/2", RoundHalfAwayFromZero, 0, ErrInvalidDecimal},
		{1, "1e-2", RoundHalfAwayFromZero, 0, ErrInvalidDecimal},
		{1, strings.Repeat("1", 65), RoundHalfAwayFromZero, 0, ErrInvalidDecimal},
		{1, "1", 0, 0, ErrInvalidRounding},
	} {
		got, err := tc.amount.MultiplyDecimal(tc.scale, tc.mode)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%d * %s (rounding %d) = %d, %v, want %d, %v", tc.amount, tc.scale, tc.mode, got, err, tc.want, tc.err)
		}
	}
}

func TestExactDecimalDivision(t *testing.T) {
	for _, tc := range []struct {
		amount Cents
		scale  string
		mode   RoundingMode
		want   Cents
		err    error
	}{
		{5, "2.0", RoundHalfAwayFromZero, 3, nil},
		{5, "-2.0", RoundHalfAwayFromZero, -3, nil},
		{-5, "2.0", RoundTowardZero, -2, nil},
		{1, "3", RoundHalfAwayFromZero, 0, nil},
		{1, "0.00000001", RoundHalfAwayFromZero, 100_000_000, nil},
		{1, "-0.00000000", RoundHalfAwayFromZero, 0, ErrDivisionByZero},
		{1, "NaN", RoundHalfAwayFromZero, 0, ErrInvalidDecimal},
		{Cents(MaxSafeCents), "0.00000001", RoundHalfAwayFromZero, 0, ErrAmountRange},
	} {
		got, err := tc.amount.DivideDecimal(tc.scale, tc.mode)
		if got != tc.want || !errors.Is(err, tc.err) {
			t.Errorf("%d / %s (rounding %d) = %d, %v, want %d, %v", tc.amount, tc.scale, tc.mode, got, err, tc.want, tc.err)
		}
	}
}
