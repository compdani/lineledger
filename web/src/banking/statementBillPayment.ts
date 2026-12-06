import { parseDecimalToCents } from '@/accounting/api'
import type { BankStatementOpenBill } from '@/banking/statementImportApi'

/** Amounts the operator typed against open bills, keyed by bill id. */
export interface StatementBillSelection {
  fullBillId: number | null
  amounts: Readonly<Record<number, string>>
}

export type StatementBillPlan =
  | { kind: 'none' }
  | { kind: 'bill'; billId: number }
  | { kind: 'allocations'; allocations: { bill_id: number; amount_cents: number }[] }
  | { kind: 'invalid'; reason: 'amount' | 'exceeds' | 'total' | 'mixed' | 'stale' }

/** Absolute cents of a statement outflow. Inflows and unsafe integers are not payable here. */
export function statementOutflowCents(amountCents: number): number | null {
  if (!Number.isSafeInteger(amountCents) || amountCents >= 0) {
    return null
  }
  const outflow = -amountCents
  return Number.isSafeInteger(outflow) ? outflow : null
}

/**
 * Chooses the record payload for one committed outflow.
 * A single bill is sent only when its open balance equals the outflow.
 * Typed amounts are integer cents and must add up to that outflow exactly.
 */
export function planStatementBillPayment(
  amountCents: number,
  bills: readonly BankStatementOpenBill[],
  selection: StatementBillSelection,
): StatementBillPlan {
  const outflow = statementOutflowCents(amountCents)
  if (outflow === null) {
    return { kind: 'none' }
  }

  const byId = new Map(bills.map((bill) => [bill.id, bill]))
  const entered = Object.entries(selection.amounts).filter(([, raw]) => raw.trim() !== '')
  if (entered.length > 0) {
    const parsed: { bill_id: number; amount_cents: number }[] = []
    let sum = 0
    let paymentType: string | null = null
    for (const [idText, raw] of entered) {
      if (!/^\d+$/.test(idText)) {
        return { kind: 'invalid', reason: 'stale' }
      }
      const billId = Number(idText)
      const bill = byId.get(billId)
      if (!bill) {
        return { kind: 'invalid', reason: 'stale' }
      }
      const cents = parseDecimalToCents(raw)
      if (cents === null || cents <= 0) {
        return { kind: 'invalid', reason: 'amount' }
      }
      if (cents > bill.open_balance_cents) {
        return { kind: 'invalid', reason: 'exceeds' }
      }
      if (paymentType !== null && paymentType !== bill.bill_type) {
        return { kind: 'invalid', reason: 'mixed' }
      }
      paymentType = bill.bill_type
      if (sum > Number.MAX_SAFE_INTEGER - cents) {
        return { kind: 'invalid', reason: 'amount' }
      }
      sum += cents
      parsed.push({ bill_id: billId, amount_cents: cents })
    }
    if (sum !== outflow) {
      return { kind: 'invalid', reason: 'total' }
    }
    parsed.sort((left, right) => left.bill_id - right.bill_id)
    return { kind: 'allocations', allocations: parsed }
  }

  if (selection.fullBillId !== null) {
    const bill = byId.get(selection.fullBillId)
    if (!bill || bill.open_balance_cents !== outflow) {
      return { kind: 'invalid', reason: 'stale' }
    }
    return { kind: 'bill', billId: bill.id }
  }

  return { kind: 'none' }
}

export function sameStatementOpenBills(
  left: readonly BankStatementOpenBill[],
  right: readonly BankStatementOpenBill[],
): boolean {
  if (left.length !== right.length) {
    return false
  }
  for (let index = 0; index < left.length; index += 1) {
    const before = left[index]
    const after = right[index]
    if (!before || !after || before.id !== after.id || before.open_balance_cents !== after.open_balance_cents) {
      return false
    }
  }
  return true
}
