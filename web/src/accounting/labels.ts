/**
 * Shared chart-of-accounts presentation data. Values mirror
 * accountClassForSubtype in internal/ledger/accounts.go, so the client can
 * group subtypes by account type without duplicating server validation.
 */

export interface AccountSubtypeOption {
  value: string
  type: string
  labelKey: string
}

export const ACCOUNT_SUBTYPES: readonly AccountSubtypeOption[] = [
  { value: 'bank', type: 'asset', labelKey: 'accountSubtypeBank' },
  { value: 'accounts_receivable', type: 'asset', labelKey: 'accountSubtypeAccountsReceivable' },
  { value: 'undeposited_funds', type: 'asset', labelKey: 'accountSubtypeUndepositedFunds' },
  { value: 'inventory', type: 'asset', labelKey: 'accountSubtypeInventory' },
  { value: 'current_asset', type: 'asset', labelKey: 'accountSubtypeCurrentAsset' },
  { value: 'fixed_asset', type: 'asset', labelKey: 'accountSubtypeFixedAsset' },
  { value: 'other_asset', type: 'asset', labelKey: 'accountSubtypeOtherAsset' },
  { value: 'accounts_payable', type: 'liability', labelKey: 'accountSubtypeAccountsPayable' },
  { value: 'credit_card', type: 'liability', labelKey: 'accountSubtypeCreditCard' },
  { value: 'tax_payable', type: 'liability', labelKey: 'accountSubtypeTaxPayable' },
  { value: 'current_liability', type: 'liability', labelKey: 'accountSubtypeCurrentLiability' },
  { value: 'long_term_liability', type: 'liability', labelKey: 'accountSubtypeLongTermLiability' },
  { value: 'other_liability', type: 'liability', labelKey: 'accountSubtypeOtherLiability' },
  { value: 'equity', type: 'equity', labelKey: 'accountSubtypeEquity' },
  { value: 'retained_earnings', type: 'equity', labelKey: 'accountSubtypeRetainedEarnings' },
  { value: 'unrestricted_net_assets', type: 'equity', labelKey: 'accountSubtypeUnrestrictedNetAssets' },
  { value: 'restricted_net_assets', type: 'equity', labelKey: 'accountSubtypeRestrictedNetAssets' },
  { value: 'endowment_net_assets', type: 'equity', labelKey: 'accountSubtypeEndowmentNetAssets' },
  { value: 'income', type: 'income', labelKey: 'accountSubtypeIncome' },
  { value: 'other_income', type: 'income', labelKey: 'accountSubtypeOtherIncome' },
  { value: 'cost_of_goods_sold', type: 'expense', labelKey: 'accountSubtypeCostOfGoodsSold' },
  { value: 'expense', type: 'expense', labelKey: 'accountSubtypeExpense' },
  { value: 'other_expense', type: 'expense', labelKey: 'accountSubtypeOtherExpense' },
]

export const ACCOUNT_TYPE_LABEL_KEYS: Record<string, string> = {
  asset: 'accountTypeAsset',
  liability: 'accountTypeLiability',
  equity: 'accountTypeEquity',
  income: 'accountTypeIncome',
  expense: 'accountTypeExpense',
}

const SUBTYPE_LABEL_KEYS: Record<string, string> = Object.fromEntries(
  ACCOUNT_SUBTYPES.map((option) => [option.value, option.labelKey]),
)

/** Curated account type for a subtype, or an empty string when unknown. */
export function accountTypeForSubtype(subtype: string): string {
  return ACCOUNT_SUBTYPES.find((option) => option.value === subtype)?.type ?? ''
}

/** Translation key for a subtype, falling back to a humanized value. */
export function subtypeLabelKey(subtype: string): string {
  return SUBTYPE_LABEL_KEYS[subtype] ?? ''
}

/** Translation key for an account type, falling back to a humanized value. */
export function accountTypeLabelKey(type: string): string {
  return ACCOUNT_TYPE_LABEL_KEYS[type] ?? ''
}

/** Humanizes an unknown snake_case enum value for display. */
export function humanizeValue(value: string): string {
  return value
    .replace(/[_-]+/g, ' ')
    .replace(/\b\w/g, (letter) => letter.toUpperCase())
}
