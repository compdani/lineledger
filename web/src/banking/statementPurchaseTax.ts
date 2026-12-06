import type { BankRulePurchaseTaxCodeOption } from '@/banking/bankRulesApi'
import { statementOutflowCents } from '@/banking/statementBillPayment'
import type { BankStatementLine, BankStatementRecordRequest } from '@/banking/statementImportApi'

/** Staff-chosen purchase tax, kept apart from suggestion and payee defaults. */
export interface StatementTaxDraft {
  overridden: boolean
  primaryId: number | null
  secondaryId: number | null
}

export interface StatementTaxChoice {
  primaryId: number | null
  secondaryId: number | null
  source: 'staff' | 'suggestion' | 'payee' | 'none'
}

export interface StatementTaxPayee {
  default_tax_code_id?: number | null
}

const emptyChoice: StatementTaxChoice = { primaryId: null, secondaryId: null, source: 'none' }

function eligibleIds(codes: readonly Pick<BankRulePurchaseTaxCodeOption, 'id'>[]): Set<number> {
  const ids = new Set<number>()
  for (const code of codes) {
    if (Number.isSafeInteger(code.id) && code.id > 0) {
      ids.add(code.id)
    }
  }
  return ids
}

/** Keeps at most two different purchase-usable codes. A lone secondary becomes primary. */
export function normalisePurchaseTaxIds(
  primary: number | null | undefined,
  secondary: number | null | undefined,
  allowed: ReadonlySet<number>,
): { primaryId: number | null; secondaryId: number | null } {
  const taken: number[] = []
  for (const id of [primary, secondary]) {
    if (typeof id !== 'number' || !allowed.has(id) || taken.includes(id)) {
      continue
    }
    taken.push(id)
    if (taken.length === 2) {
      break
    }
  }
  return { primaryId: taken[0] ?? null, secondaryId: taken[1] ?? null }
}

/**
 * Tax for one committed line. Inflows and bill payments carry none.
 * Staff overrides win; otherwise an eligible suggestion, then the payee default.
 */
export function resolveStatementPurchaseTax(
  line: Pick<BankStatementLine, 'amount_cents' | 'suggested_tax_code_id' | 'suggested_secondary_tax_code_id'>,
  draft: StatementTaxDraft,
  codes: readonly Pick<BankRulePurchaseTaxCodeOption, 'id'>[],
  payee: StatementTaxPayee | null,
  payingBill: boolean,
): StatementTaxChoice {
  if (payingBill || statementOutflowCents(line.amount_cents) === null) {
    return emptyChoice
  }
  const allowed = eligibleIds(codes)
  if (draft.overridden) {
    return { ...normalisePurchaseTaxIds(draft.primaryId, draft.secondaryId, allowed), source: 'staff' }
  }
  const suggested = normalisePurchaseTaxIds(
    line.suggested_tax_code_id,
    line.suggested_secondary_tax_code_id,
    allowed,
  )
  if (suggested.primaryId !== null) {
    return { ...suggested, source: 'suggestion' }
  }
  const payeeDefault = normalisePurchaseTaxIds(payee?.default_tax_code_id, null, allowed)
  if (payeeDefault.primaryId !== null) {
    return { ...payeeDefault, source: 'payee' }
  }
  return emptyChoice
}

/** Tax fields for an expense post. Bill payments and other branches stay empty. */
export function statementExpenseTaxBody(input: {
  isOutflow: boolean
  payingBill: boolean
  choice: StatementTaxChoice
  contactId: number | null
  rememberVendorDefault: boolean
}): Pick<BankStatementRecordRequest, 'tax_code_id' | 'secondary_tax_code_id' | 'remember_vendor_default'> {
  if (!input.isOutflow || input.payingBill) {
    return {}
  }
  const body: Pick<BankStatementRecordRequest, 'tax_code_id' | 'secondary_tax_code_id' | 'remember_vendor_default'> = {}
  if (input.choice.primaryId) {
    body.tax_code_id = input.choice.primaryId
  }
  if (input.choice.secondaryId) {
    body.secondary_tax_code_id = input.choice.secondaryId
  }
  if (input.contactId) {
    body.remember_vendor_default = input.rememberVendorDefault
  }
  return body
}

export function statementTaxErrorKind(message: string): 'filed' | 'duplicate' | 'unavailable' | null {
  const text = message.toLowerCase()
  if (text.includes('already been filed')) {
    return 'filed'
  }
  if (text.includes('two different tax')) {
    return 'duplicate'
  }
  if (text.includes('no longer available for purchases')) {
    return 'unavailable'
  }
  return null
}
