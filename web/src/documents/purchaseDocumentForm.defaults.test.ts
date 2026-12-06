import { describe, expect, it } from 'vitest'
import { purchaseDefaultTaxCodeId, type PurchaseTaxCode } from './purchaseDocumentForm'

describe('purchaseDefaultTaxCodeId', () => {
  it('uses a default only while it is active and usable for purchases', () => {
    const code = (id: number, applies_to: string, is_active: boolean) => ({ id, applies_to, is_active }) as unknown as PurchaseTaxCode
    const codes = [code(1, 'both', true), code(2, 'purchase_only', true), code(3, 'sale_only', true), code(4, 'both', false)]
    expect([1, 2, 3, 4, 9, 0, null].map((id) => purchaseDefaultTaxCodeId(id, codes))).toEqual([1, 2, null, null, null, null, null])
  })
})
