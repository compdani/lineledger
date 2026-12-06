/**
 * Purchase-tax cents for pay-now expenses.
 *
 * Rates stay decimal strings. Rounding matches ledger.TaxForRatePercent:
 * half away from zero, with no binary floating point.
 */

const RATE = /^\d{1,12}(?:\.\d{1,8})?$/

function roundHalfAwayFromZero(numerator: bigint, denominator: bigint): bigint | null {
  if (denominator <= 0n) {
    return null
  }
  const negative = numerator < 0n
  const absolute = negative ? -numerator : numerator
  let quotient = absolute / denominator
  const remainder = absolute % denominator
  if (remainder * 2n >= denominator) {
    quotient += 1n
  }
  const signed = negative ? -quotient : quotient
  if (signed > BigInt(Number.MAX_SAFE_INTEGER) || signed < BigInt(Number.MIN_SAFE_INTEGER)) {
    return null
  }
  return signed
}

/** "5" -> 5.00, "9.975" stays 9.975, "7.5" -> 7.50. */
export function formatRatePercent(ratePercent: string): string {
  const trimmed = ratePercent.trim()
  if (!RATE.test(trimmed)) {
    return trimmed
  }
  const [whole, fraction = ''] = trimmed.split('.')
  if (fraction.length <= 2) {
    return `${whole}.${fraction.padEnd(2, '0')}`
  }
  const significant = fraction.slice(0, 4).replace(/0+$/, '')
  return `${whole}.${significant}`
}

/**
 * Tax label with its rate. A name that already shows this rate is left as-is.
 */
export function taxLabelWithRate(name: string, ratePercent: string): string {
  const formatted = formatRatePercent(ratePercent)
  const shown = name.match(/(\d+(?:[.,]\d+)?)\s*%/g) ?? []
  for (const token of shown) {
    const numeric = token.replace('%', '').trim().replace(',', '.')
    if (formatRatePercent(numeric) === formatted) {
      return name
    }
  }
  const label = name.trim()
  return label ? `${label} ${formatted}%` : `${formatted}%`
}

/** Exact single-rounded tax cents for a percentage rate string such as "9.975". */
export function taxForRatePercent(amountCents: number, ratePercent: string): number | null {
  if (!Number.isSafeInteger(amountCents)) {
    return null
  }
  const trimmed = ratePercent.trim()
  if (trimmed === '') {
    return 0
  }
  if (!RATE.test(trimmed)) {
    return null
  }
  const [whole, fraction = ''] = trimmed.split('.')
  const denominator = 10n ** BigInt(fraction.length)
  const numerator = BigInt(whole + fraction)
  const tax = roundHalfAwayFromZero(BigInt(amountCents) * numerator, denominator * 100n)
  return tax === null ? null : Number(tax)
}
