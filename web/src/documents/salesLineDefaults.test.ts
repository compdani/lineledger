import { describe, expect, it } from 'vitest'
import { centsToDecimalString } from '@/accounting/api'
import { applyCatalogItem, type CatalogSalesItem } from './salesLineDefaults'

const item: CatalogSalesItem = {
  id: 4,
  name: 'No Service',
  description: 'Simple cremation, no service',
  income_account_id: 12,
  default_price_cents: 99300,
  default_tax_code_id: 7,
  default_secondary_tax_code_id: 8,
  track_inventory: false,
}

const taxCodes = [
  { id: 7, applies_to: 'both', is_active: true },
  { id: 8, applies_to: 'sale_only', is_active: true },
]

describe('applyCatalogItem', () => {
  it('fills a blank line and keeps a priced line', () => {
    // Mirrors InvoiceItemPickKeepsPriceTest.
    const fresh = applyCatalogItem(
      {
        account_id: null,
        description: '',
        unit_price: '',
        tax_code_id: null,
        secondary_tax_code_id: null,
      },
      item,
      centsToDecimalString,
      taxCodes,
      true,
    )
    expect(fresh).toMatchObject({
      account_id: 12,
      description: 'Simple cremation, no service',
      unit_price: '993.00',
      tax_code_id: 7,
      secondary_tax_code_id: 8,
    })

    const priced = applyCatalogItem(
      {
        account_id: 3,
        description: 'Professional services',
        unit_price: '3495.00',
        tax_code_id: null,
        secondary_tax_code_id: null,
      },
      item,
      centsToDecimalString,
      taxCodes,
      true,
    )
    expect(priced).toMatchObject({
      account_id: 12,
      description: 'Professional services',
      unit_price: '3495.00',
      tax_code_id: null,
      secondary_tax_code_id: null,
    })
  })

  it('promotes a usable sales secondary and clears a pair with no usable defaults', () => {
    const codes = [...taxCodes, { id: 9, applies_to: 'purchase_only', is_active: true },
      { id: 10, applies_to: 'both', is_active: false }]
    const existing = {
      account_id: 12,
      description: 'Previous item',
      unit_price: '5.00',
      tax_code_id: 7,
      secondary_tax_code_id: 8,
    }
    const promoted = applyCatalogItem(existing, { ...item, default_tax_code_id: 9 }, centsToDecimalString, codes)
    expect(promoted).toMatchObject({ tax_code_id: 8, secondary_tax_code_id: null })
    const cleared = applyCatalogItem(existing, {
      ...item, default_tax_code_id: 9, default_secondary_tax_code_id: 10,
    }, centsToDecimalString, codes)
    expect(cleared).toMatchObject({ tax_code_id: null, secondary_tax_code_id: null })
  })

  it('applies catalog defaults to a tracked item', () => {
    const next = applyCatalogItem(
      {
        account_id: null,
        description: '',
        unit_price: '',
        tax_code_id: null,
        secondary_tax_code_id: null,
      },
      { ...item, track_inventory: true },
      centsToDecimalString,
      taxCodes,
      true,
    )
    expect(next.account_id).toBe(item.income_account_id)
    expect(next.description).toBe(item.description)
  })
})
