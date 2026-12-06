import { describe, expect, it } from 'vitest'
import {
  normalisePurchaseTaxIds,
  resolveStatementPurchaseTax,
  statementExpenseTaxBody,
  statementTaxErrorKind,
  type StatementTaxDraft,
} from '@/banking/statementPurchaseTax'

const codes = [
  { id: 701, code: 'GST', name: 'Federal', rate: '5', is_recoverable: true },
  { id: 702, code: 'QST', name: 'Provincial', rate: '9.975', is_recoverable: true },
]

const untouched: StatementTaxDraft = { overridden: false, primaryId: null, secondaryId: null }

describe('resolveStatementPurchaseTax', () => {
  it('uses an eligible suggestion, then a payee default, and lets staff clear both', () => {
    const suggested = resolveStatementPurchaseTax(
      { amount_cents: -11300, suggested_tax_code_id: 702, suggested_secondary_tax_code_id: 701 },
      untouched,
      codes,
      { default_tax_code_id: 701 },
      false,
    )
    expect(suggested).toEqual({ primaryId: 702, secondaryId: 701, source: 'suggestion' })

    const fromPayee = resolveStatementPurchaseTax(
      { amount_cents: -11300, suggested_tax_code_id: 999, suggested_secondary_tax_code_id: null },
      untouched,
      codes,
      { default_tax_code_id: 701 },
      false,
    )
    expect(fromPayee).toEqual({ primaryId: 701, secondaryId: null, source: 'payee' })

    const cleared = resolveStatementPurchaseTax(
      { amount_cents: -11300, suggested_tax_code_id: 701, suggested_secondary_tax_code_id: 702 },
      { overridden: true, primaryId: null, secondaryId: null },
      codes,
      { default_tax_code_id: 701 },
      false,
    )
    expect(cleared).toEqual({ primaryId: null, secondaryId: null, source: 'staff' })
  })

  it('drops duplicate and ineligible codes and ignores tax on inflows and bill payments', () => {
    expect(normalisePurchaseTaxIds(701, 701, new Set([701, 702]))).toEqual({
      primaryId: 701,
      secondaryId: null,
    })
    expect(normalisePurchaseTaxIds(null, 702, new Set([701, 702]))).toEqual({
      primaryId: 702,
      secondaryId: null,
    })
    expect(
      resolveStatementPurchaseTax(
        { amount_cents: -100, suggested_tax_code_id: 701 },
        { overridden: true, primaryId: 701, secondaryId: 701 },
        codes,
        null,
        false,
      ),
    ).toEqual({ primaryId: 701, secondaryId: null, source: 'staff' })
    expect(
      resolveStatementPurchaseTax(
        { amount_cents: 100, suggested_tax_code_id: 701, suggested_secondary_tax_code_id: 702 },
        untouched,
        codes,
        { default_tax_code_id: 701 },
        false,
      ).source,
    ).toBe('none')
    expect(
      resolveStatementPurchaseTax(
        { amount_cents: -100, suggested_tax_code_id: 701 },
        untouched,
        codes,
        null,
        true,
      ),
    ).toEqual({ primaryId: null, secondaryId: null, source: 'none' })
  })
})

describe('statementExpenseTaxBody', () => {
  const choice = { primaryId: 701, secondaryId: 702, source: 'suggestion' as const }

  it('sends tax and the remember option only for an expense', () => {
    expect(
      statementExpenseTaxBody({
        isOutflow: true,
        payingBill: false,
        choice,
        contactId: 3,
        rememberVendorDefault: false,
      }),
    ).toEqual({ tax_code_id: 701, secondary_tax_code_id: 702, remember_vendor_default: false })
    expect(
      statementExpenseTaxBody({
        isOutflow: true,
        payingBill: true,
        choice,
        contactId: 3,
        rememberVendorDefault: true,
      }),
    ).toEqual({})
    expect(
      statementExpenseTaxBody({
        isOutflow: false,
        payingBill: false,
        choice,
        contactId: 3,
        rememberVendorDefault: true,
      }),
    ).toEqual({})
    expect(
      statementExpenseTaxBody({
        isOutflow: true,
        payingBill: false,
        choice: { primaryId: null, secondaryId: null, source: 'none' },
        contactId: null,
        rememberVendorDefault: true,
      }),
    ).toEqual({})
  })
})

describe('statementTaxErrorKind', () => {
  it('recognises filed-period, duplicate, and unavailable tax refusals', () => {
    expect(statementTaxErrorKind('The tax return covering this transaction has already been filed.')).toBe('filed')
    expect(statementTaxErrorKind('choose two different tax codes')).toBe('duplicate')
    expect(statementTaxErrorKind('That tax code is no longer available for purchases — choose another.')).toBe(
      'unavailable',
    )
    expect(statementTaxErrorKind('This transaction requires an expense or bill payment.')).toBeNull()
  })
})
