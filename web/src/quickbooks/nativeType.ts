const nativeTypeKeys: Record<string, string> = {
  BANK: 'quickbooksNativeType_BANK',
  AR: 'quickbooksNativeType_AR',
  OCASSET: 'quickbooksNativeType_OCASSET',
  FIXASSET: 'quickbooksNativeType_FIXASSET',
  AP: 'quickbooksNativeType_AP',
  CCARD: 'quickbooksNativeType_CCARD',
  OCLIAB: 'quickbooksNativeType_OCLIAB',
  LTLIAB: 'quickbooksNativeType_LTLIAB',
  EQUITY: 'quickbooksNativeType_EQUITY',
  INC: 'quickbooksNativeType_INC',
  COGS: 'quickbooksNativeType_COGS',
  EXP: 'quickbooksNativeType_EXP',
  EXINC: 'quickbooksNativeType_EXINC',
  EXEXP: 'quickbooksNativeType_EXEXP',
  NONPOSTING: 'quickbooksNativeType_NONPOSTING',
}

/** Readable QuickBooks type, or the raw code when it is not one of the known types. */
export function quickBooksNativeTypeLabel(translate: (key: string) => string, code?: string): string {
  if (!code) return ''
  const key = nativeTypeKeys[code]
  return key ? translate(key) : code
}
