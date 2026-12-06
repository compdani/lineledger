package ledger

import (
	"encoding/json"
	"errors"
	"math"
	"math/big"
	"regexp"
	"strconv"
)

// MaxSafeCents is the largest integer shared exactly by PocketBase Number fields
// and the web client.
const MaxSafeCents int64 = 1<<53 - 1

var (
	ErrAmountRange     = errors.New("amount is outside the supported cent range")
	ErrInvalidAmount   = errors.New("amount must be an integer number of cents")
	ErrInvalidDecimal  = errors.New("expected fixed-point decimal text")
	ErrInvalidRounding = errors.New("unsupported rounding mode")
	ErrDivisionByZero  = errors.New("cannot divide by zero")

	fixedDecimal = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)
	jsonInteger  = regexp.MustCompile(`^-?(0|[1-9][0-9]*)$`)
)

type Cents int64

func NewCents(value int64) (Cents, error) {
	if value < -MaxSafeCents || value > MaxSafeCents {
		return 0, ErrAmountRange
	}
	return Cents(value), nil
}

// ParseCents decodes JSON decimal digits before any float64 conversion.
func ParseCents(number json.Number) (Cents, error) {
	if !jsonInteger.MatchString(string(number)) {
		return 0, ErrInvalidAmount
	}
	value, err := number.Int64()
	if err != nil {
		if errors.Is(err, strconv.ErrRange) {
			return 0, ErrAmountRange
		}
		return 0, ErrInvalidAmount
	}
	return NewCents(value)
}

// CentsFromRecord validates the number read from a PocketBase Number field.
func CentsFromRecord(number float64) (Cents, error) {
	if math.IsNaN(number) || math.Trunc(number) != number {
		return 0, ErrInvalidAmount
	}
	if math.Abs(number) > float64(MaxSafeCents) {
		return 0, ErrAmountRange
	}
	return Cents(number), nil
}

func (c Cents) Add(other Cents) (Cents, error) {
	if c < -Cents(MaxSafeCents) || c > Cents(MaxSafeCents) ||
		other < -Cents(MaxSafeCents) || other > Cents(MaxSafeCents) {
		return 0, ErrAmountRange
	}
	// The sum of two bounded operands fits int64. Check the result before
	// persisting or returning it to a browser.
	return NewCents(int64(c) + int64(other))
}

// Sub returns c - other when the result stays inside the safe cent range.
func (c Cents) Sub(other Cents) (Cents, error) {
	if other < -Cents(MaxSafeCents) || other > Cents(MaxSafeCents) {
		return 0, ErrAmountRange
	}
	return c.Add(-other)
}

type RoundingMode uint8

const (
	RoundHalfAwayFromZero RoundingMode = iota + 1
	RoundTowardZero
)

// MultiplyDecimal scales an amount by fixed-point decimal text and rounds the
// exact result once to cents. Callers choose the rounding mode for the workflow.
func (c Cents) MultiplyDecimal(multiplier string, rounding RoundingMode) (Cents, error) {
	rate, err := parseFixedDecimal(multiplier)
	if err != nil {
		return 0, err
	}
	return c.scale(rate, rounding)
}

// DivideDecimal converts an amount by a fixed-point divisor and rounds once.
func (c Cents) DivideDecimal(divisor string, rounding RoundingMode) (Cents, error) {
	rate, err := parseFixedDecimal(divisor)
	if err != nil {
		return 0, err
	}
	if rate.Sign() == 0 {
		return 0, ErrDivisionByZero
	}
	return c.scale(rate.Inv(rate), rounding)
}

func parseFixedDecimal(value string) (*big.Rat, error) {
	// All source fixed-point fields fit inside this input-size bound.
	if len(value) > 64 || !fixedDecimal.MatchString(value) {
		return nil, ErrInvalidDecimal
	}
	rate, ok := new(big.Rat).SetString(value)
	if !ok {
		return nil, ErrInvalidDecimal
	}
	return rate, nil
}

func (c Cents) scale(rate *big.Rat, rounding RoundingMode) (Cents, error) {
	if _, err := NewCents(int64(c)); err != nil {
		return 0, err
	}
	if rounding != RoundHalfAwayFromZero && rounding != RoundTowardZero {
		return 0, ErrInvalidRounding
	}
	result := rate.Mul(rate, new(big.Rat).SetInt64(int64(c)))
	denominator := result.Denom()
	var quotient, remainder big.Int
	quotient.QuoRem(result.Num(), denominator, &remainder)
	if rounding == RoundHalfAwayFromZero {
		remainder.Abs(&remainder)
		remainder.Lsh(&remainder, 1)
		if remainder.Cmp(denominator) >= 0 {
			quotient.Add(&quotient, big.NewInt(int64(result.Sign())))
		}
	}
	if !quotient.IsInt64() {
		return 0, ErrAmountRange
	}
	return NewCents(quotient.Int64())
}
