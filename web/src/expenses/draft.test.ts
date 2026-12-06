import { describe, expect, it } from 'vitest'
import { blankExpenseLine, buildExpenseWrite, previewExpenseLine } from '@/expenses/draft'
import type { ExpenseTaxCodeOption } from '@/expenses/api'

const codes: ExpenseTaxCodeOption[] = [
  { id: 1, code: 'GST', name: 'GST (5%)', rate_percent: '5', is_recoverable: true, active: true },
  { id: 2, code: 'PST', name: 'PST', rate_percent: '7', is_recoverable: false, active: true },
]

function draft(line = blankExpenseLine(1)) {
  line.accountId = 20
  line.amount = '100.00'
  line.description = 'Meals'
  line.taxCodeId = 1
  line.taxOverride = '0.00'
  line.secondaryTaxCodeId = 2
  return buildExpenseWrite({
    paymentAccountId: 7,
    paymentAccountCurrency: 'CAD',
    homeCurrency: 'CAD',
    paymentMethodId: null,
    reference: '',
    expenseDate: '2026-11-27',
    payeeContactId: null,
    payeeName: 'Cafe',
    memo: '',
    lines: [line],
    taxCodes: codes,
  })
}

describe('buildExpenseWrite', () => {
  it('keeps an explicit zero tax override and omits a blank one', () => {
    const built = draft()
    expect(built.ok).toBe(true)
    if (!built.ok) {
      return
    }
    expect(built.body).toEqual({
      payment_account_id: 7,
      expense_date: '2026-11-27',
      payee_name: 'Cafe',
      lines: [{
        account_id: 20,
        description: 'Meals',
        amount_cents: 10000,
        tax_code_id: 1,
        tax_override_cents: 0,
        secondary_tax_code_id: 2,
      }],
    })
    expect(JSON.stringify(built.body)).toContain('"tax_override_cents":0')
    expect(JSON.stringify(built.body)).not.toContain('secondary_tax_override_cents')
    expect(JSON.stringify(built.body)).not.toContain('fx_rate')
    expect(JSON.stringify(built.body)).not.toContain('currency_code')
    expect(JSON.stringify(built.body)).not.toContain('class_id')
    expect(JSON.stringify(built.body)).not.toContain('attachment')
  })

  it('previews calculated secondary tax beside an explicit zero', () => {
    const line = blankExpenseLine(1)
    line.accountId = 20
    line.amount = '100.00'
    line.taxCodeId = 1
    line.taxOverride = '0'
    line.secondaryTaxCodeId = 2
    expect(previewExpenseLine(line, codes)).toEqual({
      amountCents: 10000,
      taxCents: 0,
      secondaryTaxCents: 700,
      totalCents: 10700,
    })
  })

  it('sends an explicit foreign rate and rejects a repeated tax code', () => {
    const foreign = buildExpenseWrite({
      paymentAccountId: 8,
      paymentAccountCurrency: 'USD',
      homeCurrency: 'CAD',
      fxRate: '1,35',
      paymentMethodId: null,
      reference: '',
      expenseDate: '2026-11-27',
      payeeContactId: 4,
      payeeName: 'Vendor',
      memo: '',
      lines: [{ ...blankExpenseLine(1), accountId: 20, amount: '1.00' }],
      taxCodes: codes,
    })
    expect(foreign).toMatchObject({ ok: true, body: { fx_rate: '1.35' } })

    const line = blankExpenseLine(2)
    line.accountId = 20
    line.amount = '1.00'
    line.taxCodeId = 1
    line.secondaryTaxCodeId = 1
    const duplicate = buildExpenseWrite({
      paymentAccountId: 7,
      paymentAccountCurrency: 'CAD',
      homeCurrency: 'cad',
      paymentMethodId: null,
      reference: '',
      expenseDate: '2026-11-27',
      payeeContactId: null,
      payeeName: 'Cafe',
      memo: '',
      lines: [line],
      taxCodes: codes,
    })
    expect(duplicate).toEqual({ ok: false, error: 'duplicate_tax' })
  })
})
