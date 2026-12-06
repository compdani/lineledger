package ledger

import "testing"

// TestLineAdjustmentsMirrorTaxCalculator mirrors
// tests/Feature/Accounting/TaxCalculatorTest.php and the rounding boundaries in
// App\Services\Posting\TaxCalculator::line: gross truncates toward zero, markup
// and discount round half away from zero, percent wins over the fixed amount,
// and the discount is clamped to the base.
func TestLineAdjustmentsMirrorTaxCalculator(t *testing.T) {
	cases := []struct {
		name       string
		quantity   string
		unit       Cents
		discount   Cents
		discountPC string
		markup     Cents
		markupPC   string
		subtotal   Cents
		discountC  Cents
		markupC    Cents
	}{
		{name: "whole quantity", quantity: "3", unit: 1500, subtotal: 4500},
		{name: "fractional quantity", quantity: "2.5", unit: 1000, subtotal: 2500},
		{name: "percent discount", quantity: "2", unit: 10000, discountPC: "10", subtotal: 18000, discountC: 2000},
		{name: "fixed discount", quantity: "1", unit: 10000, discount: 2500, subtotal: 7500, discountC: 2500},
		{name: "clamped discount", quantity: "1", unit: 5000, discount: 9999, subtotal: 0, discountC: 5000},
		{name: "percent wins", quantity: "1", unit: 8000, discount: 500, discountPC: "50", subtotal: 4000, discountC: 4000},
		{name: "percent markup", quantity: "1", unit: 10000, markupPC: "10", subtotal: 11000, markupC: 1000},
		{name: "fixed markup", quantity: "1", unit: 10000, markup: 500, subtotal: 10500, markupC: 500},
		{name: "markup then discount", quantity: "1", unit: 10000, markupPC: "10", discountPC: "10", subtotal: 9900, markupC: 1000, discountC: 1100},
		{name: "discount cannot invert a credit line", quantity: "1", unit: -1000, discountPC: "10", subtotal: -1000},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gross, err := tc.unit.MultiplyDecimal(tc.quantity, RoundTowardZero)
			if err != nil {
				t.Fatal(err)
			}
			got, err := applyLineAdjustments(gross, tc.discount, tc.discountPC, tc.markup, tc.markupPC)
			if err != nil {
				t.Fatal(err)
			}
			if got.subtotal != tc.subtotal || got.discount != tc.discountC || got.markup != tc.markupC {
				t.Fatalf("adjustments = %+v, want subtotal=%d discount=%d markup=%d", got, tc.subtotal, tc.discountC, tc.markupC)
			}
		})
	}
}

// TestLineAdjustmentRoundingBoundaries checks the half-away-from-zero rule on
// exact halves and the truncation of the gross amount.
func TestLineAdjustmentRoundingBoundaries(t *testing.T) {
	// 5% of 9.99 = 0.4995 -> 0; 5% of 10.00 = 0.5 -> 1 (half away from zero).
	gross, err := Cents(999).MultiplyDecimal("1", RoundTowardZero)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := applyLineAdjustments(gross, 0, "", 0, "5"); err != nil || got.markup != 50 {
		t.Fatalf("5%% of 999 = %+v err=%v, want 50", got, err)
	}
	if got, err := applyLineAdjustments(Cents(10), 0, "", 0, "5"); err != nil || got.markup != 1 {
		t.Fatalf("5%% of 10 = %+v err=%v, want 1", got, err)
	}
	if got, err := applyLineAdjustments(Cents(9), 0, "", 0, "5"); err != nil || got.markup != 0 {
		t.Fatalf("5%% of 9 = %+v err=%v, want 0", got, err)
	}
	// A 1.005 quantity truncates 100.5 cents to 100 before the discount.
	gross, err = Cents(100).MultiplyDecimal("1.005", RoundTowardZero)
	if err != nil {
		t.Fatal(err)
	}
	got, err := applyLineAdjustments(gross, 0, "10", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.subtotal != 90 || got.discount != 10 {
		t.Fatalf("truncated gross adjustments = %+v, want subtotal 90 discount 10", got)
	}
	if err := validateLineAdjustments(DocumentLineInput{LineDiscountPct: "100.0001"}); err == nil {
		t.Fatal("a discount over 100% must be refused")
	}
	if err := validateLineAdjustments(DocumentLineInput{LineMarkupPct: "-1"}); err == nil {
		t.Fatal("a negative markup must be refused")
	}
}
