package ledger

import (
	"fmt"
	"math/big"
	"strings"
)

// lineAdjustments is the result of applying a per-line markup then discount,
// mirroring App\Services\Posting\TaxCalculator::line.
//
// Gross is quantity × unit price truncated toward zero. A markup raises the
// line's own base (there is no separate GL leg); a discount reduces the base
// before tax. Percent wins over the fixed amount for each. The discount is
// clamped to [0, base], so a line can never invert because of its discount.
type lineAdjustments struct {
	subtotal    Cents
	discount    Cents
	markup      Cents
	discountPct string
	markupPct   string
}

func applyLineAdjustments(gross, discountCents Cents, discountPct string, markupCents Cents, markupPct string) (lineAdjustments, error) {
	out := lineAdjustments{discountPct: strings.TrimSpace(discountPct), markupPct: strings.TrimSpace(markupPct)}
	if int64(gross) < -MaxSafeCents || int64(gross) > MaxSafeCents {
		return out, fmt.Errorf("%w: line gross out of range", ErrInvalidDocument)
	}

	markup := markupCents
	if out.markupPct != "" {
		rate, err := percentRate(out.markupPct)
		if err != nil {
			return out, fmt.Errorf("%w: invalid line_markup_pct", ErrInvalidDocument)
		}
		markup, err = gross.scale(rate, RoundHalfAwayFromZero)
		if err != nil {
			return out, err
		}
	}
	if markup < 0 {
		markup = 0
	}
	base, err := gross.Add(markup)
	if err != nil {
		return out, err
	}

	discount := discountCents
	if out.discountPct != "" {
		rate, err := percentRate(out.discountPct)
		if err != nil {
			return out, fmt.Errorf("%w: invalid line_discount_pct", ErrInvalidDocument)
		}
		discount, err = base.scale(rate, RoundHalfAwayFromZero)
		if err != nil {
			return out, err
		}
	}
	if discount < 0 {
		discount = 0
	}
	// A negative base (a credit line) cannot carry a discount: TaxCalculator's
	// min($discount, $base) then max(0, ...) leaves it at zero.
	if base <= 0 {
		discount = 0
	} else if discount > base {
		discount = base
	}

	out.markup = markup
	out.discount = discount
	out.subtotal, err = base.Add(-discount)
	if err != nil {
		return out, err
	}
	return out, nil
}

// percentRate parses a percentage string into an exact fraction. The staff
// forms submit up to five decimals; Laravel's numeric rule accepts any decimal.
// A negative percentage is invalid for both discount and markup.
func percentRate(raw string) (*big.Rat, error) {
	value := strings.TrimSpace(raw)
	if value == "" {
		return nil, fmt.Errorf("empty percentage")
	}
	rate, err := parseFixedDecimal(value)
	if err != nil {
		return nil, err
	}
	if rate.Sign() < 0 {
		return nil, fmt.Errorf("negative percentage")
	}
	return new(big.Rat).Quo(rate, big.NewRat(100, 1)), nil
}

// validateLineAdjustments mirrors Laravel's staff-form rules: a discount
// percentage is between 0 and 100, markup is non-negative, and fixed amounts
// are non-negative safe cents. The REST v1 request shapes do not expose these
// fields, so this guard only sees staff and service callers.
func validateLineAdjustments(ln DocumentLineInput) error {
	if int64(ln.LineDiscountCents) < 0 || int64(ln.LineMarkupCents) < 0 {
		return fmt.Errorf("%w: a line discount or markup amount cannot be negative", ErrInvalidDocument)
	}
	if pct := strings.TrimSpace(ln.LineDiscountPct); pct != "" {
		rate, err := parseFixedDecimal(pct)
		if err != nil || rate.Sign() < 0 || rate.Cmp(big.NewRat(100, 1)) > 0 {
			return fmt.Errorf("%w: line_discount_pct must be between 0 and 100", ErrInvalidDocument)
		}
	}
	if pct := strings.TrimSpace(ln.LineMarkupPct); pct != "" {
		rate, err := parseFixedDecimal(pct)
		if err != nil || rate.Sign() < 0 {
			return fmt.Errorf("%w: line_markup_pct cannot be negative", ErrInvalidDocument)
		}
	}
	return nil
}
