import { describe, expect, it } from 'vitest'
import {
  CREDIT_MEMO_TOTAL_ERROR,
  assessCreditMemoForm,
  creditMemoQuantityScaled,
} from './creditMemoLines'

describe('credit memo line quantities', () => {
  it('accepts a quantity from -1,000,000 to 1,000,000, including zero', () => {
    expect(creditMemoQuantityScaled('0')).toBe(0)
    expect(creditMemoQuantityScaled('0.00')).toBe(0)
    expect(creditMemoQuantityScaled('-0.0')).toBe(0)
    expect(creditMemoQuantityScaled('-1')).toBe(-10000)
    expect(creditMemoQuantityScaled('1000000')).toBe(10_000_000_000)
    expect(creditMemoQuantityScaled('-1000000')).toBe(-10_000_000_000)
    expect(creditMemoQuantityScaled('1000000.0001')).toBeNull()
    expect(creditMemoQuantityScaled('-1000001')).toBeNull()
    expect(creditMemoQuantityScaled('0.00004')).toBeNull()
  })

  it('totals a negative-quantity re-charge at the net amount', () => {
    const totals = assessCreditMemoForm([
      { quantity: '1', unitPrice: '995.00', tax: '' },
      { quantity: '-1', unitPrice: '195.00', tax: '' },
      { quantity: '1', unitPrice: '40.00', tax: '' },
      { quantity: '1', unitPrice: '20.16', tax: '' },
    ])
    expect(totals).toMatchObject({ subtotal: 86016, tax: 0, total: 86016, linesValid: true, totalError: '' })
  })

  it('takes a percent discount off the line before tax', () => {
    const totals = assessCreditMemoForm([
      { quantity: '2', unitPrice: '100.00', tax: '', discountPct: '10', taxRate: '5' },
    ])
    expect(totals).toMatchObject({ subtotal: 18000, tax: 900, total: 18900, linesValid: true, totalError: '' })
  })

  it('allows a zero quantity on a line when the memo still totals above zero', () => {
    const totals = assessCreditMemoForm([
      { quantity: '0', unitPrice: '100.00', tax: '' },
      { quantity: '1', unitPrice: '50.00', tax: '' },
    ])
    expect(totals.linesValid).toBe(true)
    expect(totals.total).toBe(5000)
    expect(totals.totalError).toBe('')
  })

  it('refuses a memo whose lines net to zero', () => {
    const totals = assessCreditMemoForm([
      { quantity: '1', unitPrice: '100.00', tax: '' },
      { quantity: '-2', unitPrice: '50.00', tax: '' },
    ])
    expect(totals.linesValid).toBe(true)
    expect(totals.total).toBe(0)
    expect(totals.totalError).toBe(CREDIT_MEMO_TOTAL_ERROR)
  })

  it('refuses a memo whose tax-inclusive total is below zero', () => {
    const totals = assessCreditMemoForm([
      { quantity: '1', unitPrice: '100.00', tax: '' },
      { quantity: '-1', unitPrice: '95.00', tax: '-11.40' },
    ])
    expect(totals).toMatchObject({
      subtotal: 500,
      tax: -1140,
      total: -640,
      linesValid: true,
      totalError: CREDIT_MEMO_TOTAL_ERROR,
    })
  })
})
