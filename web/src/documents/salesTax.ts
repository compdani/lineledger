/**
 * Line tax in integer cents. The rate is a percentage ("5", "9.975"), and the
 * tax is half away from zero, matching TaxCalculator / taxForCode. Primary and
 * secondary taxes both use the pre-tax subtotal; the secondary tax is not
 * compounded onto the primary tax.
 */
export function taxCentsFromPercent(subtotalCents: number, ratePercent: string): number | null {
  if (!Number.isSafeInteger(subtotalCents)) {
    return null
  }
  const trimmed = ratePercent.trim()
  if (!/^\d+(?:\.\d+)?$/.test(trimmed)) {
    return null
  }
  const [whole, fraction = ''] = trimmed.split('.')
  const digits = `${whole}${fraction}`.replace(/^0+(?=\d)/, '')
  const rate = BigInt(digits)
  const scale = 10n ** BigInt(fraction.length + 2)
  return Number(divHalfAway(BigInt(subtotalCents) * rate, scale))
}

export interface LineAdjustmentAmounts {
  subtotal: number
  discount: number
  markup: number
}

/**
 * Mirrors TaxCalculator::line: the markup raises the gross, then the discount
 * comes off the marked-up base. Percent wins over the fixed amount (the forms
 * only submit percentages). Both percentages round half away from zero and the
 * discount clamps to [0, base].
 */
export function lineAdjustmentCents(
  grossCents: number,
  discountPct: string,
  markupPct: string,
): LineAdjustmentAmounts | null {
  if (!Number.isSafeInteger(grossCents)) {
    return null
  }
  const markup = percentOf(grossCents, markupPct)
  if (markup === null) {
    return null
  }
  const base = grossCents + Math.max(0, markup)
  const discount = percentOf(base, discountPct)
  if (discount === null) {
    return null
  }
  let appliedDiscount = Math.max(0, discount)
  if (base <= 0) {
    appliedDiscount = 0
  } else if (appliedDiscount > base) {
    appliedDiscount = base
  }
  return { subtotal: base - appliedDiscount, discount: appliedDiscount, markup: Math.max(0, markup) }
}

function percentOf(cents: number, percent: string): number | null {
  const trimmed = percent.trim()
  if (trimmed === '') {
    return 0
  }
  if (!/^\d+(?:\.\d+)?$/.test(trimmed)) {
    return null
  }
  const [whole, fraction = ''] = trimmed.split('.')
  const digits = `${whole}${fraction}`.replace(/^0+(?=\d)/, '')
  const rate = BigInt(digits)
  const scale = 10n ** BigInt(fraction.length + 2)
  return Number(divHalfAway(BigInt(cents) * rate, scale))
}

function divHalfAway(numerator: bigint, denominator: bigint): bigint {
  const negative = numerator < 0n
  const absolute = negative ? -numerator : numerator
  let quotient = absolute / denominator
  const remainder = absolute % denominator
  if (remainder * 2n >= denominator) {
    quotient += 1n
  }
  return negative ? -quotient : quotient
}
