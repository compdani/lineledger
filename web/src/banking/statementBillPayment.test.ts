import { describe, expect, it } from 'vitest'
import type { BankStatementOpenBill } from '@/banking/statementImportApi'
import { planStatementBillPayment, sameStatementOpenBills, statementOutflowCents } from '@/banking/statementBillPayment'

function bill(overrides: Partial<BankStatementOpenBill> = {}): BankStatementOpenBill {
  return {
    id: 8,
    bill_no: 'BILL-8',
    bill_type: 'vendor',
    due_date: '2026-05-20',
    open_balance_cents: 2500,
    ...overrides,
  }
}

describe('planStatementBillPayment', () => {
  const bills = [
    bill({ id: 8, open_balance_cents: 2500 }),
    bill({ id: 9, bill_no: 'BILL-9', due_date: '2026-05-25', open_balance_cents: 4000 }),
  ]

  it('uses integer cents for one full bill or an exact split', () => {
    expect(statementOutflowCents(-2500)).toBe(2500)
    expect(statementOutflowCents(2500)).toBeNull()
    expect(planStatementBillPayment(2500, bills, { fullBillId: 8, amounts: {} })).toEqual({ kind: 'none' })
    expect(planStatementBillPayment(-2500, bills, { fullBillId: 8, amounts: { 8: '  ' } })).toEqual({
      kind: 'bill',
      billId: 8,
    })
    expect(
      planStatementBillPayment(-2500, bills, {
        fullBillId: 8,
        amounts: { 9: '15.00', 8: '10' },
      }),
    ).toEqual({
      kind: 'allocations',
      allocations: [
        { bill_id: 8, amount_cents: 1000 },
        { bill_id: 9, amount_cents: 1500 },
      ],
    })
  })

  it('rejects floats, short totals, over-allocation, mixed bill types, and a stale full bill', () => {
    expect(planStatementBillPayment(-2500, bills, { fullBillId: null, amounts: { 8: '10.001' } }).kind).toBe(
      'invalid',
    )
    expect(planStatementBillPayment(-2500, bills, { fullBillId: null, amounts: { 8: '10.00' } })).toMatchObject({
      reason: 'total',
    })
    expect(planStatementBillPayment(-2500, bills, { fullBillId: null, amounts: { 8: '30.00' } })).toMatchObject({
      reason: 'exceeds',
    })
    expect(
      planStatementBillPayment(-2500, [bill({ id: 8, open_balance_cents: 2000 }), bill({ id: 9, bill_type: 'employee_reimbursement', open_balance_cents: 2000 })], {
        fullBillId: null,
        amounts: { 8: '10.00', 9: '15.00' },
      }),
    ).toMatchObject({ reason: 'mixed' })
    expect(planStatementBillPayment(-2500, bills, { fullBillId: 9, amounts: {} })).toMatchObject({
      reason: 'stale',
    })
    expect(planStatementBillPayment(-2500, bills, { fullBillId: null, amounts: {} })).toEqual({ kind: 'none' })
  })

  it('compares open balances without treating a reordered list as unchanged', () => {
    expect(sameStatementOpenBills(bills, [...bills])).toBe(true)
    expect(sameStatementOpenBills(bills, [bills[1]!, bills[0]!])).toBe(false)
    expect(sameStatementOpenBills(bills, [bill({ id: 8, open_balance_cents: 2400 }), bills[1]!])).toBe(false)
  })
})