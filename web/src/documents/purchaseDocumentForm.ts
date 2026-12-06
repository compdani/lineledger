import { usableDefaultTaxCodeId } from '@/documents/taxDefaults'
import { parseDecimalToCents } from '@/accounting/api'
import { lineSubtotalCents, type DocumentLineInput, type DocumentLineResult } from '@/documents/api'
import { lineAdjustmentCents, taxCentsFromPercent } from '@/documents/salesTax'

/**
 * Shared line/form model for the purchase documents whose Laravel forms carry
 * item, account, discount, two tax codes and (on bills and reimbursements) a
 * manual amount per selected code: bills, reimbursements, purchase orders and
 * vendor credits.
 *
 * The same functions feed the Vue form and the Vitest payload tests, so a form
 * test proves the exact body a browser save sends.
 */

export interface PurchaseTaxCode {
  id: number
  code?: string
  name?: string
  rate?: string
  is_active?: boolean
  applies_to?: string
}

export interface PurchaseLineForm {
  key: number
  item_id: number | null
  account_id: number | null
  description: string
  quantity: string
  unit_price: string
  discount_pct: string
  service_date: string
  tax_code_id: number | null
  secondary_tax_code_id: number | null
  /** Manual amount per tax code id, as typed. Keyed by code so a code that
   * moves from the secondary slot to the primary keeps its amount. */
  tax_overrides: Record<string, string>
  class_id: number | null
  location_id: number | null
  fund_id: number | null
}

export interface PurchaseLineAmounts {
  subtotal: number
  primaryTax: number
  secondaryTax: number
  total: number
  valid: boolean
}

export type PurchaseLineError =
  | 'account'
  | 'unit_price'
  | 'quantity'
  | 'discount'
  | 'tax'
  | 'override'

export type PurchaseLineBuild =
  | { ok: true; line: DocumentLineInput }
  | { ok: false; error: PurchaseLineError }

/**
 * TaxCode::defaultForPurchases(): a stored default is used only while the code
 * is still active and purchase-usable; otherwise the line stays blank.
 */
export function purchaseDefaultTaxCodeId(
  codeId: number | null | undefined,
  codes: PurchaseTaxCode[],
): number | null {
  return usableDefaultTaxCodeId(codeId, codes, 'purchase_only')
}

export function blankPurchaseLine(key: number): PurchaseLineForm {
  return {
    key,
    item_id: null,
    account_id: null,
    description: '',
    quantity: '1',
    unit_price: '0.00',
    discount_pct: '',
    service_date: '',
    tax_code_id: null,
    secondary_tax_code_id: null,
    tax_overrides: {},
    class_id: null,
    location_id: null,
    fund_id: null,
  }
}

export function purchaseLineFromResult(line: DocumentLineResult, key: number): PurchaseLineForm {
  const overrides: Record<string, string> = {}
  if (line.tax_code_id && typeof line.tax_override_cents === 'number') {
    overrides[String(line.tax_code_id)] = centsField(line.tax_override_cents)
  }
  if (line.secondary_tax_code_id && typeof line.secondary_tax_override_cents === 'number') {
    overrides[String(line.secondary_tax_code_id)] = centsField(line.secondary_tax_override_cents)
  }
  return {
    key,
    item_id: line.item_id ?? null,
    account_id: line.account_id,
    description: line.description,
    quantity: line.quantity,
    unit_price: centsField(line.unit_price_cents),
    discount_pct: line.line_discount_pct ?? '',
    service_date: line.service_date ?? '',
    tax_code_id: line.tax_code_id ?? null,
    secondary_tax_code_id: line.secondary_tax_code_id ?? null,
    tax_overrides: overrides,
    class_id: line.class_id ?? null,
    location_id: line.location_id ?? null,
    fund_id: line.fund_id ?? null,
  }
}

function centsField(cents: number): string {
  const negative = cents < 0
  const digits = String(Math.abs(cents)).padStart(3, '0')
  return `${negative ? '-' : ''}${digits.slice(0, -2)}.${digits.slice(-2)}`
}

/** Drop override entries whose code is no longer on the line, in either slot. */
export function prunePurchaseOverrides(line: PurchaseLineForm): PurchaseLineForm {
  const keep = new Set(
    [line.tax_code_id, line.secondary_tax_code_id]
      .filter((id): id is number => typeof id === 'number' && id > 0)
      .map(String),
  )
  let changed = false
  const next: Record<string, string> = {}
  for (const [code, value] of Object.entries(line.tax_overrides)) {
    if (keep.has(code)) {
      next[code] = value
    } else {
      changed = true
    }
  }
  return changed ? { ...line, tax_overrides: next } : line
}

export function purchaseLineAmounts(
  line: PurchaseLineForm,
  codes: readonly PurchaseTaxCode[],
): PurchaseLineAmounts {
  const unit = parseDecimalToCents(line.unit_price.trim() === '' ? '0' : line.unit_price)
  const quantity = parseQuantity(line.quantity)
  const gross = unit === null ? null : lineSubtotalCents(unit, line.quantity)
  const discount =
    gross !== null ? lineAdjustmentCents(gross, line.discount_pct, '') : null
  if (unit === null || quantity === null || gross === null || discount === null || quantity <= 0) {
    return { subtotal: 0, primaryTax: 0, secondaryTax: 0, total: 0, valid: false }
  }
  const subtotal = discount.subtotal
  const byId = new Map(codes.map((code) => [code.id, code]))
  const primary = taxForLine(line.tax_code_id, line.tax_overrides, subtotal, byId)
  const secondary = taxForLine(line.secondary_tax_code_id, line.tax_overrides, subtotal, byId)
  if (primary === null || secondary === null) {
    return { subtotal, primaryTax: 0, secondaryTax: 0, total: subtotal, valid: false }
  }
  return {
    subtotal,
    primaryTax: primary,
    secondaryTax: secondary,
    total: subtotal + primary + secondary,
    valid: true,
  }
}

function taxForLine(
  codeId: number | null,
  overrides: Record<string, string>,
  subtotal: number,
  codes: ReadonlyMap<number, PurchaseTaxCode>,
): number | null {
  if (codeId === null) {
    return 0
  }
  const typed = overrides[String(codeId)]
  if (typed !== undefined && typed.trim() !== '') {
    return parseDecimalToCents(typed)
  }
  const code = codes.get(codeId)
  return code ? taxCentsFromPercent(subtotal, code.rate ?? "0") : 0
}

function parseQuantity(text: string): number | null {
  const trimmed = text.trim()
  if (!/^\d+(?:\.\d+)?$/.test(trimmed)) {
    return null
  }
  const quantity = Number(trimmed)
  return Number.isFinite(quantity) ? quantity : null
}

export interface PurchaseLineOptions {
  /** Bills and reimbursements persist the manual per-code amounts. */
  overrides: boolean
  /** Purchase-order and vendor-credit forms allow a line with no account. */
  accountRequired: boolean
  /**
   * Whether the document's line input has a line_tax_cents field. Bills,
   * reimbursements, invoices, credit memos, sales receipts and both sales
   * editors do; purchase orders and vendor credits compute tax server-side
   * from the codes and reject the extra key under strict JSON decoding.
   */
  lineTax?: boolean
}

/**
 * The wire shape one line takes. `line_tax_cents` is zero for coded lines: the
 * server applies each code's rate (or the manual amount) exactly once. Keeping
 * a client total here would make a round-trip depend on display rounding.
 */
export function buildPurchaseLine(
  line: PurchaseLineForm,
  opts: PurchaseLineOptions,
): PurchaseLineBuild {
  if (opts.accountRequired && !line.account_id) {
    return { ok: false, error: 'account' }
  }
  const unit = parseDecimalToCents(line.unit_price)
  if (unit === null) {
    return { ok: false, error: 'unit_price' }
  }
  const quantity = parseQuantity(line.quantity)
  if (quantity === null || quantity <= 0) {
    return { ok: false, error: 'quantity' }
  }
  if (!validDiscount(line.discount_pct)) {
    return { ok: false, error: 'discount' }
  }
  if (line.tax_code_id !== null && line.tax_code_id === line.secondary_tax_code_id) {
    return { ok: false, error: 'tax' }
  }
  const overrides: { tax_override_cents?: number; secondary_tax_override_cents?: number } = {}
  if (opts.overrides) {
    const primary = overrideCents(line, line.tax_code_id)
    if (primary === 'invalid') {
      return { ok: false, error: 'override' }
    }
    const secondary = overrideCents(line, line.secondary_tax_code_id)
    if (secondary === 'invalid') {
      return { ok: false, error: 'override' }
    }
    if (primary !== null) overrides.tax_override_cents = primary
    if (secondary !== null) overrides.secondary_tax_override_cents = secondary
  }
  const payload: DocumentLineInput = {
    account_id: line.account_id ?? 0,
    description: line.description.trim(),
    quantity: line.quantity.trim(),
    unit_price_cents: unit,
    line_tax_cents: 0,
    ...(line.item_id ? { item_id: line.item_id } : {}),
    ...(line.tax_code_id ? { tax_code_id: line.tax_code_id } : {}),
    ...(line.secondary_tax_code_id ? { secondary_tax_code_id: line.secondary_tax_code_id } : {}),
    ...(line.class_id ? { class_id: line.class_id } : {}),
    ...(line.location_id ? { location_id: line.location_id } : {}),
    ...(line.fund_id ? { fund_id: line.fund_id } : {}),
    ...(line.discount_pct.trim() ? { line_discount_pct: line.discount_pct.trim() } : {}),
    ...(line.service_date.trim() ? { service_date: line.service_date.trim() } : {}),
    ...overrides,
  }
  if (opts.lineTax === false) {
    delete (payload as { line_tax_cents?: number }).line_tax_cents
  }
  return { ok: true, line: payload }
}

function overrideCents(line: PurchaseLineForm, codeId: number | null): number | null | 'invalid' {
  if (codeId === null) {
    return null
  }
  const raw = line.tax_overrides[String(codeId)]
  if (raw === undefined || raw.trim() === '') {
    return null
  }
  const cents = parseDecimalToCents(raw)
  return cents === null ? 'invalid' : cents
}

function validDiscount(text: string): boolean {
  const trimmed = text.trim()
  if (trimmed === '') {
    return true
  }
  return /^\d+(?:\.\d+)?$/.test(trimmed) && Number(trimmed) <= 100
}

export interface BillFormInput {
  contact_id: number | null
  new_contact_name?: string
  bill_no: string
  vendor_reference: string
  bill_date: string
  due_date: string
  terms_id: number | null
  memo: string
  lines: PurchaseLineForm[]
}

export interface BillWriteBody {
  contact_id: number
  bill_type: 'vendor'
  bill_no?: string
  vendor_reference?: string
  bill_date: string
  due_date: string
  terms_id?: number
  memo?: string
  lines: DocumentLineInput[]
}

export type BillBuild =
  | { ok: true; payload: BillWriteBody }
  | { ok: false; error: 'vendor' | 'date' | 'lines' | PurchaseLineError }

export function buildBillPayload(form: BillFormInput): BillBuild {
  if (!form.contact_id && !(form.new_contact_name ?? '').trim()) {
    return { ok: false, error: 'vendor' }
  }
  if (!validDateRange(form.bill_date, form.due_date)) {
    return { ok: false, error: 'date' }
  }
  const lines: DocumentLineInput[] = []
  for (const line of form.lines) {
    const built = buildPurchaseLine(line, { overrides: true, accountRequired: true })
    if (!built.ok) {
      return { ok: false, error: built.error }
    }
    lines.push(built.line)
  }
  if (lines.length === 0) {
    return { ok: false, error: 'lines' }
  }
  const payload: BillWriteBody = {
    contact_id: form.contact_id ?? 0,
    ...((form.new_contact_name ?? '').trim() ? { new_contact_name: (form.new_contact_name ?? '').trim() } : {}),
    bill_type: 'vendor',
    bill_date: form.bill_date.trim(),
    due_date: form.due_date.trim(),
    ...(form.bill_no.trim() ? { bill_no: form.bill_no.trim() } : {}),
    ...(form.vendor_reference.trim() ? { vendor_reference: form.vendor_reference.trim() } : {}),
    ...(form.terms_id ? { terms_id: form.terms_id } : {}),
    ...(form.memo.trim() ? { memo: form.memo.trim() } : {}),
    lines,
  }
  return { ok: true, payload }
}

export interface ReimbursementFormInput {
  contact_id: number | null
  bill_no: string
  bill_date: string
  due_date: string
  memo: string
  lines: PurchaseLineForm[]
}

export interface ReimbursementWriteBody {
  contact_id: number
  bill_type: 'employee_reimbursement'
  bill_no?: string
  bill_date: string
  due_date: string
  memo?: string
  lines: DocumentLineInput[]
}

export type ReimbursementBuild =
  | { ok: true; payload: ReimbursementWriteBody }
  | { ok: false; error: 'employee' | 'date' | 'lines' | PurchaseLineError }

export function buildReimbursementPayload(form: ReimbursementFormInput): ReimbursementBuild {
  if (!form.contact_id) {
    return { ok: false, error: 'employee' }
  }
  if (!validDateRange(form.bill_date, form.due_date)) {
    return { ok: false, error: 'date' }
  }
  const lines: DocumentLineInput[] = []
  for (const line of form.lines) {
    const built = buildPurchaseLine(line, { overrides: true, accountRequired: true })
    if (!built.ok) {
      return { ok: false, error: built.error }
    }
    lines.push(built.line)
  }
  if (lines.length === 0) {
    return { ok: false, error: 'lines' }
  }
  return {
    ok: true,
    payload: {
      contact_id: form.contact_id,
      bill_type: 'employee_reimbursement',
      ...(form.bill_no.trim() ? { bill_no: form.bill_no.trim() } : {}),
      bill_date: form.bill_date.trim(),
      due_date: form.due_date.trim(),
      ...(form.memo.trim() ? { memo: form.memo.trim() } : {}),
      lines,
    },
  }
}

function validDateRange(start: string, end: string): boolean {
  if (!/^\d{4}-\d{2}-\d{2}$/.test(start) || !/^\d{4}-\d{2}-\d{2}$/.test(end)) {
    return false
  }
  return end >= start
}
