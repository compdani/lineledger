import { describe, expect, it } from 'vitest'
import { lineAdjustmentCents, taxCentsFromPercent } from './salesTax'

describe('taxCentsFromPercent', () => {
  it('rounds each tax on the same subtotal, half away from zero', () => {
    // Mirrors TaxCalculator::line and InvoiceSecondaryTaxTest (GST 5% + PST 7% of 100.00).
    expect(taxCentsFromPercent(10000, '5')).toBe(500)
    expect(taxCentsFromPercent(10000, '7')).toBe(700)
    // 9.975% of 100.00 is 9.975, which rounds to 9.98, not QST-on-GST.
    expect(taxCentsFromPercent(10000, '9.975')).toBe(998)
    // 5% of 333 cents is 16.65, which rounds to 17 on each line.
    expect(taxCentsFromPercent(333, '5')).toBe(17)
    expect(taxCentsFromPercent(-10000, '5')).toBe(-500)
  })
})

describe('lineAdjustmentCents', () => {
  it('matches TaxCalculator::line percent and fixed clamping', () => {
    expect(lineAdjustmentCents(20000, '10', '')).toEqual({ subtotal: 18000, discount: 2000, markup: 0 })
    expect(lineAdjustmentCents(8000, '50', '')).toEqual({ subtotal: 4000, discount: 4000, markup: 0 })
    expect(lineAdjustmentCents(10000, '10', '10')).toEqual({ subtotal: 9900, discount: 1100, markup: 1000 })
    expect(lineAdjustmentCents(5000, '200', '')).toEqual({ subtotal: 0, discount: 5000, markup: 0 })
    expect(lineAdjustmentCents(-1000, '10', '')).toEqual({ subtotal: -1000, discount: 0, markup: 0 })
    expect(lineAdjustmentCents(100, '10', '')).toEqual({ subtotal: 90, discount: 10, markup: 0 })
  })
})
