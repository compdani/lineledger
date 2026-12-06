import { usableDefaultTaxPair } from '@/documents/taxDefaults'
import { parseDecimalToCents } from '@/accounting/api'

/**
 * Catalog defaults for a sales line. Invoices preserve a price that was
 * already entered. Other forms replace the price and tax pair.
 */
export interface CatalogSalesItem {
  id: number
  name: string
  description: string
  income_account_id: number
  default_price_cents: number
  default_tax_code_id?: number
  default_secondary_tax_code_id?: number
  track_inventory?: boolean
}

export interface SalesLineDefaults {
  account_id: number | null
  description: string
  unit_price: string
  tax_code_id: number | null
  secondary_tax_code_id: number | null
}

export function lineHasPrice(unitPrice: string): boolean {
  const text = unitPrice.trim()
  if (text === '') {
    return false
  }
  const cents = parseDecimalToCents(text)
  return cents !== null && cents !== 0
}

export function applyCatalogItem<T extends SalesLineDefaults>(
  line: T,
  item: CatalogSalesItem,
  priceText: (cents: number) => string,
  taxCodes: Parameters<typeof usableDefaultTaxPair>[2],
  keepPricedLine = false,
): T {
  const next = { ...line }
  if (item.income_account_id) {
    next.account_id = item.income_account_id
  }
  if (!keepPricedLine || next.description.trim() === '') {
    next.description = item.description.trim() || item.name
  }
  if (!keepPricedLine || !lineHasPrice(line.unit_price)) {
    next.unit_price = priceText(item.default_price_cents)
    const [primary, secondary] = usableDefaultTaxPair(
      item.default_tax_code_id, item.default_secondary_tax_code_id, taxCodes, 'sale_only',
    )
    next.tax_code_id = primary
    next.secondary_tax_code_id = secondary
  }
  return next
}
