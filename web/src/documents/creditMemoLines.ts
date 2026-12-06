import { lineSubtotalCents, parseQuantityToScaledUnits } from '@/documents/api'
import { parseDecimalToCents } from '@/accounting/api'
import { lineAdjustmentCents, taxCentsFromPercent } from '@/documents/salesTax'

/** Staff credit-memo quantities, matching the Laravel form: -1,000,000 to 1,000,000, including zero. */
export const CREDIT_MEMO_QUANTITY_MIN = -1_000_000
export const CREDIT_MEMO_QUANTITY_MAX = 1_000_000

export const CREDIT_MEMO_TOTAL_ERROR = 'The credit memo total must be greater than zero.'

const QUANTITY_SCALE = 10_000

export interface CreditMemoMoneyLine {
  quantity: string
  unitPrice: string
  tax: string
  /** Percent text. When set, tax is calculated and the typed tax amount is ignored. */
  taxRate?: string
  secondaryTaxRate?: string
  /** Per-line discount percentage, taken off the gross before tax. */
  discountPct?: string
}

export interface CreditMemoLineAmounts {
  subtotal: number
  tax: number
  total: number
  valid: boolean
}

export interface CreditMemoFormAssessment {
  subtotal: number
  tax: number
  total: number
  /** Every line has a quantity in range and a non-negative price. Zero quantity is valid. */
  linesValid: boolean
  /** Set when the lines are valid and the tax-inclusive total is zero or less. */
  totalError: string
}

/**
 * Scaled quantity (four decimal places) or null when the text is not a quantity
 * inside the credit-memo range. Zero is accepted.
 */
export function creditMemoQuantityScaled(raw: string): number | null {
  const scaled = parseQuantityToScaledUnits(raw)
  if (scaled === null) {
    return null
  }
  if (scaled < CREDIT_MEMO_QUANTITY_MIN * QUANTITY_SCALE || scaled > CREDIT_MEMO_QUANTITY_MAX * QUANTITY_SCALE) {
    return null
  }
  return scaled
}

export function assessCreditMemoLine(line: CreditMemoMoneyLine): CreditMemoLineAmounts {
  const quantity = creditMemoQuantityScaled(line.quantity)
  const unit = line.unitPrice.trim() === '' ? null : parseDecimalToCents(line.unitPrice)
  const gross =
    unit !== null && quantity !== null ? lineSubtotalCents(unit, line.quantity) : null
  const adjusted = gross === null ? null : lineAdjustmentCents(gross, line.discountPct ?? '', '')
  const subtotal = adjusted?.subtotal ?? null
  const coded = Boolean(line.taxRate || line.secondaryTaxRate)
  let tax: number | null
  if (coded) {
    if (subtotal === null) {
      tax = null
    } else {
      const primary = line.taxRate ? taxCentsFromPercent(subtotal, line.taxRate) : 0
      const secondary = line.secondaryTaxRate ? taxCentsFromPercent(subtotal, line.secondaryTaxRate) : 0
      tax = primary === null || secondary === null ? null : primary + secondary
    }
  } else {
    tax = line.tax.trim() === '' ? 0 : parseDecimalToCents(line.tax)
  }
  const discountValid =
    (line.discountPct ?? '').trim() === '' ||
    (/^\d+(?:\.\d+)?$/.test((line.discountPct ?? '').trim()) && Number(line.discountPct) <= 100)
  const valid =
    subtotal !== null && adjusted !== null && tax !== null && unit !== null && unit >= 0 && quantity !== null && discountValid
  return {
    subtotal: subtotal ?? 0,
    tax: tax ?? 0,
    total: (subtotal ?? 0) + (tax ?? 0),
    valid,
  }
}

/** Totals use the same per-line math the staff API stores. A non-positive total is refused before save. */
export function assessCreditMemoForm(lines: CreditMemoMoneyLine[]): CreditMemoFormAssessment {
  let subtotal = 0
  let tax = 0
  let linesValid = lines.length > 0
  for (const line of lines) {
    const amount = assessCreditMemoLine(line)
    if (!amount.valid) {
      linesValid = false
      continue
    }
    subtotal += amount.subtotal
    tax += amount.tax
  }
  const total = subtotal + tax
  return {
    subtotal,
    tax,
    total,
    linesValid,
    totalError: linesValid && total <= 0 ? CREDIT_MEMO_TOTAL_ERROR : '',
  }
}
