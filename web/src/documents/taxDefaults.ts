interface DefaultTaxCode {
  id: number
  is_active?: boolean
  applies_to?: string
}

type TaxSide = 'purchase_only' | 'sale_only'
type TaxID = number | null | undefined

export function usableDefaultTaxCodeId(
  id: TaxID,
  codes: readonly DefaultTaxCode[],
  side: TaxSide,
): number | null {
  return codes.find((code) =>
    code.id === id && code.is_active === true && (code.applies_to === side || code.applies_to === 'both'),
  )?.id ?? null
}

export function usableDefaultTaxPair(
  primary: TaxID,
  secondary: TaxID,
  codes: readonly DefaultTaxCode[],
  side: TaxSide,
): [number | null, number | null] {
  const first = usableDefaultTaxCodeId(primary, codes, side)
  const second = usableDefaultTaxCodeId(secondary, codes, side)
  return first === null ? [second, null] : [first, second]
}
