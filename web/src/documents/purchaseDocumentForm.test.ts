import { describe, expect, it } from 'vitest'
import type { DocumentLineResult } from '@/documents/api'
import {
  blankPurchaseLine,
  buildBillPayload,
  buildPurchaseLine,
  buildReimbursementPayload,
  prunePurchaseOverrides,
  purchaseLineAmounts,
  purchaseLineFromResult,
} from '@/documents/purchaseDocumentForm'

const codes = [
  { id: 7, code: 'GST', rate: '5' },
  { id: 8, code: 'PST', rate: '7' },
]

function line(overrides: Partial<ReturnType<typeof blankPurchaseLine>> = {}) {
  return {
    ...blankPurchaseLine(1),
    account_id: 5,
    description: 'Paper',
    quantity: '2',
    unit_price: '50.00',
    tax_code_id: 7,
    secondary_tax_code_id: 8,
    tax_overrides: { '7': '4.00', '8': '6.75' },
    class_id: 11,
    location_id: 12,
    fund_id: 13,
    ...overrides,
  }
}

describe('purchase document payload builders', () => {
  it('sends both tax codes and their per-code manual amounts', () => {
    const built = buildBillPayload({
      contact_id: 4,
      bill_no: 'BILL-1',
      vendor_reference: 'REF-1',
      bill_date: '2026-03-01',
      due_date: '2026-03-31',
      terms_id: 3,
      memo: 'Memo',
      lines: [line({ discount_pct: '10' })],
    })
    expect(built.ok).toBe(true)
    if (!built.ok) return
    expect(built.payload).toEqual({
      contact_id: 4,
      bill_type: 'vendor',
      bill_no: 'BILL-1',
      vendor_reference: 'REF-1',
      bill_date: '2026-03-01',
      due_date: '2026-03-31',
      terms_id: 3,
      memo: 'Memo',
      lines: [
        {
          account_id: 5,
          description: 'Paper',
          quantity: '2',
          unit_price_cents: 5000,
          line_tax_cents: 0,
          tax_code_id: 7,
          secondary_tax_code_id: 8,
          tax_override_cents: 400,
          secondary_tax_override_cents: 675,
          class_id: 11,
          location_id: 12,
          fund_id: 13,
          line_discount_pct: '10',
        },
      ],
    })
  })

  it('rebuilds the same body from a stored line, so reopening and saving is lossless', () => {
    const stored: DocumentLineResult = {
      id: 9,
      account_id: 5,
      item_id: 21,
      description: 'Paper',
      quantity: '2.0000',
      unit_price_cents: 5000,
      line_subtotal_cents: 9000,
      line_tax_cents: 400,
      secondary_tax_cents: 675,
      line_total_cents: 10075,
      line_order: 0,
      tax_code_id: 7,
      secondary_tax_code_id: 8,
      tax_override_cents: 400,
      secondary_tax_override_cents: 675,
      class_id: 11,
      location_id: 12,
      fund_id: 13,
      line_discount_pct: '10',
    }
    const reopened = purchaseLineFromResult(stored, 5)
    expect(reopened.tax_overrides).toEqual({ '7': '4.00', '8': '6.75' })
    const built = buildPurchaseLine(reopened, { overrides: true, accountRequired: true })
    expect(built.ok).toBe(true)
    if (!built.ok) return
    expect(built.line.tax_override_cents).toBe(400)
    expect(built.line.secondary_tax_override_cents).toBe(675)
    expect(built.line.item_id).toBe(21)
    expect(built.line.class_id).toBe(11)
  })

  it('prunes an override when its code is removed and never sends another code amount', () => {
    const dropped = prunePurchaseOverrides(line({ secondary_tax_code_id: null }))
    expect(dropped.tax_overrides).toEqual({ '7': '4.00' })
    const built = buildPurchaseLine(dropped, { overrides: true, accountRequired: true })
    expect(built.ok).toBe(true)
    if (!built.ok) return
    expect(built.line.secondary_tax_override_cents).toBeUndefined()
    expect(built.line.secondary_tax_code_id).toBeUndefined()
  })

  it('uses the computed tax until a manual amount is typed', () => {
    const computed = purchaseLineAmounts(line({ tax_overrides: {}, discount_pct: '10' }), codes)
    expect(computed.valid).toBe(true)
    expect(computed.primaryTax).toBe(450) // 5% of 900
    expect(computed.secondaryTax).toBe(630) // 7% of 900
    const overridden = purchaseLineAmounts(line(), codes)
    expect(overridden.primaryTax).toBe(400)
    expect(overridden.secondaryTax).toBe(675)
  })

  it('builds a reimbursement with the same line fields', () => {
    const built = buildReimbursementPayload({
      contact_id: 14,
      bill_no: 'REIM-1',
      bill_date: '2026-03-01',
      due_date: '2026-03-01',
      memo: '',
      lines: [line({ class_id: null, location_id: null, fund_id: null })],
    })
    expect(built.ok).toBe(true)
    if (!built.ok) return
    expect(built.payload.bill_type).toBe('employee_reimbursement')
    expect(built.payload.lines[0].tax_override_cents).toBe(400)
  })

  it('omits line_tax_cents for purchase orders and vendor credits', () => {
    const built = buildPurchaseLine(line(), { overrides: false, accountRequired: true, lineTax: false })
    expect(built.ok).toBe(true)
    if (!built.ok) return
    expect('line_tax_cents' in built.line).toBe(false)
    expect(built.line.tax_override_cents).toBeUndefined()
  })

  it('rejects duplicate tax codes and invalid overrides before a request', () => {
    const duplicate = buildPurchaseLine(
      line({ secondary_tax_code_id: 7 }),
      { overrides: true, accountRequired: true },
    )
    expect(duplicate).toEqual({ ok: false, error: 'tax' })
    const invalid = buildPurchaseLine(
      line({ tax_overrides: { '7': 'four' } }),
      { overrides: true, accountRequired: true },
    )
    expect(invalid).toEqual({ ok: false, error: 'override' })
  })
})
