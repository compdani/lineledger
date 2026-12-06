import { describe, expect, it } from 'vitest'
import { formatRatePercent, taxForRatePercent, taxLabelWithRate } from '@/expenses/tax'

describe('expense purchase tax', () => {
  it('rounds half away from zero for percentage rates', () => {
    expect(taxForRatePercent(10000, '5')).toBe(500)
    expect(taxForRatePercent(10, '5')).toBe(1)
    expect(taxForRatePercent(1, '5')).toBe(0)
    expect(taxForRatePercent(10000, '9.975')).toBe(998)
    expect(taxForRatePercent(-10, '5')).toBe(-1)
    expect(taxForRatePercent(10000, '0')).toBe(0)
    expect(taxForRatePercent(10000, '')).toBe(0)
    expect(taxForRatePercent(10000, '-5')).toBeNull()
    expect(taxForRatePercent(1.5, '5')).toBeNull()
  })

  it('formats rates and skips a label that already shows that rate', () => {
    expect(formatRatePercent('5')).toBe('5.00')
    expect(formatRatePercent('7.5')).toBe('7.50')
    expect(formatRatePercent('9.975')).toBe('9.975')
    expect(taxLabelWithRate('GST (5%)', '5')).toBe('GST (5%)')
    expect(taxLabelWithRate('PST', '7')).toBe('PST 7.00%')
  })
})
