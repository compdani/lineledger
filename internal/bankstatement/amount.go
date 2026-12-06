package bankstatement

import (
	"fmt"
	"math/big"
	"regexp"
	"strings"
)

var (
	amountParenPattern     = regexp.MustCompile(`^\((.*)\)$`)
	amountDebitWordPattern = regexp.MustCompile(`(?i)\b(dr|debit)\b`)
	amountSideWordPattern  = regexp.MustCompile(`(?i)\b(cr|dr|credit|debit)\b`)
	amountKeepPattern      = regexp.MustCompile(`[^0-9.,]`)
	amountNumericPattern   = regexp.MustCompile(`^(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)$`)
)

// ParseAmount parses a bank-export monetary string into exact integer cents
// without float64 arithmetic. It mirrors App\Services\Banking\Import\Support\AmountParser
// while enforcing MaxSafeCents bounds and exact half-away-from-zero rounding.
//
// Supported forms include:
//   - "1,234.56", "$1 234.56", "CA$1,234.56" (Anglo, decimalSeparator=".")
//   - "1.234,56", "1 234,56" (EU, decimalSeparator=",")
//   - "(45.00)" / "($45.00)" (accounting parentheses = negative)
//   - "45.00 CR" / "45.00 DR" / "45.00 DEBIT" / "45.00 CREDIT"
//   - ASCII "-" and Unicode minus "−" (U+2212)
//
// Returns (0, false, nil) when value is blank/whitespace, (cents, true, nil) on
// success, or (0, false, ErrInvalidAmount / ErrAmountRange) on failure.
func ParseAmount(value string, decimalSeparator string) (int64, bool, error) {
	raw := strings.TrimSpace(value)
	if raw == "" {
		return 0, false, nil
	}

	if decimalSeparator != "," {
		decimalSeparator = "."
	}

	negative := false

	// Parentheses denote a negative amount: "(45.00)".
	if m := amountParenPattern.FindStringSubmatch(raw); len(m) == 2 {
		negative = true
		raw = m[1]
	}

	// Leading/trailing CR (credit, +) or DR (debit, -) markers.
	if amountDebitWordPattern.MatchString(raw) {
		negative = true
	}
	raw = amountSideWordPattern.ReplaceAllString(raw, "")

	if strings.ContainsRune(raw, '-') || strings.ContainsRune(raw, '\u2212') {
		negative = true
	}

	// Keep only digits and the two numeric separators, matching AmountParser.php.
	clean := amountKeepPattern.ReplaceAllString(raw, "")
	if decimalSeparator == "," {
		// EU style: '.' is the thousands separator, ',' is the decimal point.
		clean = strings.ReplaceAll(clean, ".", "")
		clean = strings.ReplaceAll(clean, ",", ".")
	} else {
		// Anglo style: ',' is the thousands separator.
		clean = strings.ReplaceAll(clean, ",", "")
	}

	if clean == "" || !amountNumericPattern.MatchString(clean) {
		return 0, false, fmt.Errorf("%w: %q", ErrInvalidAmount, value)
	}

	cents, err := decimalStringToCents(clean)
	if err != nil {
		return 0, false, err
	}

	if cents == 0 {
		return 0, true, nil
	}
	if negative {
		cents = -cents
	}
	return cents, true, nil
}

// decimalStringToCents converts an unsigned normalized decimal string (digits
// with optional single '.') to exact integer cents using big.Rat with
// half-away-from-zero rounding and MaxSafeCents overflow checking.
func decimalStringToCents(unsignedDecimal string) (int64, error) {
	if len(unsignedDecimal) > 64 {
		return 0, ErrAmountRange
	}
	rat, ok := new(big.Rat).SetString(unsignedDecimal)
	if !ok {
		return 0, fmt.Errorf("%w: %q", ErrInvalidAmount, unsignedDecimal)
	}
	rat.Mul(rat, big.NewRat(100, 1))

	denom := rat.Denom()
	var quotient, remainder big.Int
	quotient.QuoRem(rat.Num(), denom, &remainder)

	// Unsigned input => half away from zero means remainder*2 >= denom rounds up.
	remainder.Lsh(&remainder, 1)
	if remainder.Cmp(denom) >= 0 {
		quotient.Add(&quotient, big.NewInt(1))
	}

	if !quotient.IsInt64() {
		return 0, ErrAmountRange
	}
	cents := quotient.Int64()
	if cents < 0 || cents > MaxSafeCents {
		return 0, ErrAmountRange
	}
	return cents, nil
}
