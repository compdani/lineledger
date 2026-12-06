import { parseDecimalToCents } from '@/accounting/api'
import { taxForRatePercent } from '@/expenses/tax'
import type { ExpenseLineResult, ExpenseTaxCodeOption } from '@/expenses/api'

/** Laravel reference validation used 40; the Go expense API rejects above 120. */
export const EXPENSE_REFERENCE_MAX = 120
export const EXPENSE_PAYEE_MAX = 255

export interface ExpenseLineForm {
  key: number
  accountId: number | null
  description: string
  amount: string
  taxCodeId: number | null
  taxOverride: string
  secondaryTaxCodeId: number | null
  secondaryTaxOverride: string
  classId: number | null
  locationId: number | null
  fundId: number | null
}

export interface ExpenseDraftInput {
  paymentAccountId: number | null
  paymentAccountCurrency: string
  homeCurrency: string
  fxRate?: string
  paymentMethodId: number | null
  reference: string
  expenseDate: string
  payeeContactId: number | null
  payeeName: string
  newPayeeName?: string
  memo: string
  lines: ExpenseLineForm[]
  taxCodes: readonly Pick<ExpenseTaxCodeOption, 'id'>[]
}

export type ExpenseDraftError =
  | 'payment_account'
  | 'date'
  | 'payee'
  | 'payee_length'
  | 'reference'
  | 'lines'
  | 'amount'
  | 'tax'
  | 'duplicate_tax'
  | 'fx_rate'

export interface ExpenseLineWrite {
  account_id: number
  description?: string
  amount_cents: number
  tax_code_id?: number
  tax_override_cents?: number
  secondary_tax_code_id?: number
  secondary_tax_override_cents?: number
  class_id?: number
  location_id?: number
  fund_id?: number
}

/** Strict create/update body. Optional zeros are included; absent overrides are omitted. */
export interface ExpenseWritePayload {
  payment_account_id: number
  payment_method_id?: number
  fx_rate?: string
  reference?: string
  expense_date: string
  payee_contact_id?: number
  payee_name: string
  new_payee_name?: string
  memo?: string
  lines: ExpenseLineWrite[]
}

export type ExpenseDraftResult =
  | { ok: true; body: ExpenseWritePayload }
  | { ok: false; error: ExpenseDraftError }

export function blankExpenseLine(key: number): ExpenseLineForm {
  return {
    key,
    accountId: null,
    description: '',
    amount: '0.00',
    taxCodeId: null,
    taxOverride: '',
    secondaryTaxCodeId: null,
    secondaryTaxOverride: '',
    classId: null,
    locationId: null,
    fundId: null,
  }
}

export function expenseLineFromResult(line: ExpenseLineResult, key: number): ExpenseLineForm {
  return {
    key,
    accountId: line.account_id,
    description: line.description,
    amount: centsField(line.amount_cents),
    taxCodeId: line.tax_code_id ?? null,
    taxOverride: overrideField(line.tax_override_cents),
    secondaryTaxCodeId: line.secondary_tax_code_id ?? null,
    secondaryTaxOverride: overrideField(line.secondary_tax_override_cents),
    classId: line.class_id ?? null,
    locationId: line.location_id ?? null,
    fundId: line.fund_id ?? null,
  }
}

function centsField(cents: number): string {
  const negative = cents < 0
  const digits = String(Math.abs(cents)).padStart(3, '0')
  return `${negative ? '-' : ''}${digits.slice(0, -2)}.${digits.slice(-2)}`
}

function overrideField(cents: number | null | undefined): string {
  if (typeof cents !== 'number') {
    return ''
  }
  return centsField(cents)
}

export function isIsoDate(value: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(value)) {
    return false
  }
  const [year, month, day] = value.split('-').map((part) => Number(part))
  const date = new Date(Date.UTC(year, month - 1, day))
  return date.getUTCFullYear() === year && date.getUTCMonth() === month - 1 && date.getUTCDate() === day
}

export function paymentAccountIsForeign(accountCurrency: string, homeCurrency: string): boolean {
  const account = accountCurrency.trim().toUpperCase()
  const home = homeCurrency.trim().toUpperCase()
  if (!account || !home) {
    return false
  }
  return account !== home
}

function runeLength(value: string): number {
  return [...value].length
}

interface ResolvedTax {
  primaryId: number | null
  secondaryId: number | null
  primaryOverride: number | null
  secondaryOverride: number | null
}

function resolveTaxes(line: ExpenseLineForm, allowed: ReadonlySet<number>): ResolvedTax | 'tax' | 'duplicate_tax' | 'amount' {
  const chosen: number[] = []
  for (const id of [line.taxCodeId, line.secondaryTaxCodeId]) {
    if (id === null) {
      continue
    }
    if (!Number.isSafeInteger(id) || id <= 0 || !allowed.has(id)) {
      return 'tax'
    }
    if (!chosen.includes(id)) {
      chosen.push(id)
    }
  }
  if (chosen.length > 2) {
    return 'duplicate_tax'
  }
  const primaryId = chosen[0] ?? null
  const secondaryId = chosen[1] ?? null
  if (line.taxCodeId !== null && line.secondaryTaxCodeId !== null && line.taxCodeId === line.secondaryTaxCodeId) {
    return 'duplicate_tax'
  }
  const primaryOverride = overrideFor(line.taxCodeId, line.taxOverride, primaryId, secondaryId)
  const secondaryOverride = overrideFor(line.secondaryTaxCodeId, line.secondaryTaxOverride, primaryId, secondaryId)
  if (primaryOverride === 'invalid' || secondaryOverride === 'invalid') {
    return 'amount'
  }
  return {
    primaryId,
    secondaryId,
    primaryOverride: primaryOverride === 'skip' ? null : primaryOverride,
    secondaryOverride: secondaryOverride === 'skip' ? null : secondaryOverride,
  }
}

function overrideFor(
  sourceId: number | null,
  raw: string,
  primaryId: number | null,
  secondaryId: number | null,
): number | null | 'skip' | 'invalid' {
  if (sourceId === null || (sourceId !== primaryId && sourceId !== secondaryId)) {
    return 'skip'
  }
  const trimmed = raw.trim()
  if (trimmed === '') {
    return null
  }
  const cents = parseDecimalToCents(trimmed)
  if (cents === null) {
    return 'invalid'
  }
  return cents
}

export interface LinePreview {
  amountCents: number
  taxCents: number
  secondaryTaxCents: number
  totalCents: number
}

export function previewExpenseLine(
  line: ExpenseLineForm,
  codes: readonly ExpenseTaxCodeOption[],
): LinePreview | null {
  const amountCents = parseDecimalToCents(line.amount.trim() === '' ? '0' : line.amount)
  if (amountCents === null) {
    return null
  }
  const byId = new Map(codes.map((code) => [code.id, code]))
  const primary = taxPortion(line.taxCodeId, line.taxOverride, amountCents, byId)
  const secondary = taxPortion(line.secondaryTaxCodeId, line.secondaryTaxOverride, amountCents, byId)
  if (primary === null || secondary === null) {
    return null
  }
  const total = amountCents + primary + secondary
  if (!Number.isSafeInteger(total)) {
    return null
  }
  return { amountCents, taxCents: primary, secondaryTaxCents: secondary, totalCents: total }
}

function taxPortion(
  codeId: number | null,
  override: string,
  amountCents: number,
  codes: ReadonlyMap<number, ExpenseTaxCodeOption>,
): number | null {
  if (codeId === null) {
    return 0
  }
  const trimmed = override.trim()
  if (trimmed !== '') {
    return parseDecimalToCents(trimmed)
  }
  const code = codes.get(codeId)
  if (!code) {
    return 0
  }
  return taxForRatePercent(amountCents, code.rate_percent)
}

export interface TaxBreakdownRow {
  id: number
  label: string
  taxCents: number
}

export function expenseTaxRows(
  portions: readonly { taxCodeId: number | null; taxCents: number; secondaryTaxCodeId: number | null; secondaryTaxCents: number }[],
  codes: readonly ExpenseTaxCodeOption[],
  labelFor: (code: ExpenseTaxCodeOption) => string,
): TaxBreakdownRow[] {
  const rows = new Map<number, TaxBreakdownRow>()
  for (const portion of portions) {
    addTax(rows, portion.taxCodeId, portion.taxCents, codes, labelFor)
    addTax(rows, portion.secondaryTaxCodeId, portion.secondaryTaxCents, codes, labelFor)
  }
  return [...rows.values()]
}

function addTax(
  rows: Map<number, TaxBreakdownRow>,
  id: number | null,
  cents: number,
  codes: readonly ExpenseTaxCodeOption[],
  labelFor: (code: ExpenseTaxCodeOption) => string,
): void {
  if (id === null || cents === 0) {
    return
  }
  const existing = rows.get(id)
  if (existing) {
    existing.taxCents += cents
    return
  }
  const code = codes.find((item) => item.id === id)
  rows.set(id, { id, label: code ? labelFor(code) : `#${id}`, taxCents: cents })
}

/**
 * The server derives currency from the payment account and looks up a rate
 * at posting time when the draft has no override.
 */
export function buildExpenseWrite(input: ExpenseDraftInput): ExpenseDraftResult {
  if (input.paymentAccountId === null || !Number.isSafeInteger(input.paymentAccountId) || input.paymentAccountId <= 0) {
    return { ok: false, error: 'payment_account' }
  }
  const isForeign = paymentAccountIsForeign(input.paymentAccountCurrency, input.homeCurrency)
  const rate = isForeign ? input.fxRate?.trim().replace(',', '.') ?? '' : ''
  if (rate && (!/^\+?[0-9]{0,10}(?:\.[0-9]{0,8})?$/.test(rate) || !/[1-9]/.test(rate))) {
    return { ok: false, error: 'fx_rate' }
  }
  if (!isIsoDate(input.expenseDate)) {
    return { ok: false, error: 'date' }
  }
  const payeeName = input.payeeName.trim() || (input.newPayeeName ?? '').trim()
  if (!payeeName) {
    return { ok: false, error: 'payee' }
  }
  if (runeLength(payeeName) > EXPENSE_PAYEE_MAX) {
    return { ok: false, error: 'payee_length' }
  }
  const reference = input.reference.trim()
  if (runeLength(reference) > EXPENSE_REFERENCE_MAX) {
    return { ok: false, error: 'reference' }
  }
  if (input.lines.length === 0) {
    return { ok: false, error: 'lines' }
  }
  const allowed = new Set(input.taxCodes.map((code) => code.id))
  const lines: ExpenseLineWrite[] = []
  for (const line of input.lines) {
    if (line.accountId === null || !Number.isSafeInteger(line.accountId) || line.accountId <= 0) {
      return { ok: false, error: 'lines' }
    }
    const amount = parseDecimalToCents(line.amount.trim())
    if (amount === null) {
      return { ok: false, error: 'amount' }
    }
    const taxes = resolveTaxes(line, allowed)
    if (taxes === 'tax' || taxes === 'duplicate_tax') {
      return { ok: false, error: taxes }
    }
    if (taxes === 'amount') {
      return { ok: false, error: 'amount' }
    }
    const written: ExpenseLineWrite = {
      account_id: line.accountId,
      amount_cents: amount,
    }
    const description = line.description.trim()
    if (description) {
      written.description = description
    }
    if (line.classId !== null) written.class_id = line.classId
    if (line.locationId !== null) written.location_id = line.locationId
    if (line.fundId !== null) written.fund_id = line.fundId
    if (taxes.primaryId !== null) {
      written.tax_code_id = taxes.primaryId
      const override = taxes.primaryId === line.taxCodeId ? taxes.primaryOverride : taxes.secondaryOverride
      if (override !== null) {
        written.tax_override_cents = override
      }
    }
    if (taxes.secondaryId !== null) {
      written.secondary_tax_code_id = taxes.secondaryId
      const override = taxes.secondaryId === line.secondaryTaxCodeId ? taxes.secondaryOverride : taxes.primaryOverride
      if (override !== null) {
        written.secondary_tax_override_cents = override
      }
    }
    lines.push(written)
  }
  const body: ExpenseWritePayload = {
    payment_account_id: input.paymentAccountId,
    expense_date: input.expenseDate,
    payee_name: payeeName,
    lines,
  }
  if (rate) {
    body.fx_rate = rate
  }
  if (input.paymentMethodId !== null && input.paymentMethodId > 0) {
    body.payment_method_id = input.paymentMethodId
  }
  if (reference) {
    body.reference = reference
  }
  if (input.payeeContactId !== null && input.payeeContactId > 0) {
    body.payee_contact_id = input.payeeContactId
  }
  if ((input.newPayeeName ?? '').trim()) {
    body.new_payee_name = (input.newPayeeName ?? '').trim()
  }
  const memo = input.memo.trim()
  if (memo) {
    body.memo = memo
  }
  return { ok: true, body }
}
