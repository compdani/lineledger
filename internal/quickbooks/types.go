package quickbooks

import "strings"

// AccountType is the LineLedger account class an imported account belongs to.
type AccountType string

const (
	AccountTypeAsset     AccountType = "asset"
	AccountTypeLiability AccountType = "liability"
	AccountTypeEquity    AccountType = "equity"
	AccountTypeIncome    AccountType = "income"
	AccountTypeExpense   AccountType = "expense"
)

// Subtype is LineLedger's account subtype. The values match AccountSubtype in
// the Laravel application and the accounts.subtype column.
type Subtype string

const (
	SubtypeBank               Subtype = "bank"
	SubtypeAccountsReceivable Subtype = "accounts_receivable"
	SubtypeUndepositedFunds   Subtype = "undeposited_funds"
	SubtypeInventory          Subtype = "inventory"
	SubtypeCurrentAsset       Subtype = "current_asset"
	SubtypeFixedAsset         Subtype = "fixed_asset"
	SubtypeOtherAsset         Subtype = "other_asset"

	SubtypeAccountsPayable   Subtype = "accounts_payable"
	SubtypeCreditCard        Subtype = "credit_card"
	SubtypeTaxPayable        Subtype = "tax_payable"
	SubtypeCurrentLiability  Subtype = "current_liability"
	SubtypeLongTermLiability Subtype = "long_term_liability"
	SubtypeOtherLiability    Subtype = "other_liability"

	SubtypeEquity                Subtype = "equity"
	SubtypeRetainedEarnings      Subtype = "retained_earnings"
	SubtypeUnrestrictedNetAssets Subtype = "unrestricted_net_assets"
	SubtypeRestrictedNetAssets   Subtype = "restricted_net_assets"
	SubtypeEndowmentNetAssets    Subtype = "endowment_net_assets"

	SubtypeIncome      Subtype = "income"
	SubtypeOtherIncome Subtype = "other_income"

	SubtypeCostOfGoodsSold Subtype = "cost_of_goods_sold"
	SubtypeExpense         Subtype = "expense"
	SubtypeOtherExpense    Subtype = "other_expense"
)

// allSubtypes follows AccountSubtype::cases() order so diagnostics list the
// valid values exactly as the Laravel importer does.
var allSubtypes = []Subtype{
	SubtypeBank,
	SubtypeAccountsReceivable,
	SubtypeUndepositedFunds,
	SubtypeInventory,
	SubtypeCurrentAsset,
	SubtypeFixedAsset,
	SubtypeOtherAsset,
	SubtypeAccountsPayable,
	SubtypeCreditCard,
	SubtypeTaxPayable,
	SubtypeCurrentLiability,
	SubtypeLongTermLiability,
	SubtypeOtherLiability,
	SubtypeEquity,
	SubtypeRetainedEarnings,
	SubtypeUnrestrictedNetAssets,
	SubtypeRestrictedNetAssets,
	SubtypeEndowmentNetAssets,
	SubtypeIncome,
	SubtypeOtherIncome,
	SubtypeCostOfGoodsSold,
	SubtypeExpense,
	SubtypeOtherExpense,
}

var subtypeTypes = map[Subtype]AccountType{
	SubtypeBank:               AccountTypeAsset,
	SubtypeAccountsReceivable: AccountTypeAsset,
	SubtypeUndepositedFunds:   AccountTypeAsset,
	SubtypeInventory:          AccountTypeAsset,
	SubtypeCurrentAsset:       AccountTypeAsset,
	SubtypeFixedAsset:         AccountTypeAsset,
	SubtypeOtherAsset:         AccountTypeAsset,

	SubtypeAccountsPayable:   AccountTypeLiability,
	SubtypeCreditCard:        AccountTypeLiability,
	SubtypeTaxPayable:        AccountTypeLiability,
	SubtypeCurrentLiability:  AccountTypeLiability,
	SubtypeLongTermLiability: AccountTypeLiability,
	SubtypeOtherLiability:    AccountTypeLiability,

	SubtypeEquity:                AccountTypeEquity,
	SubtypeRetainedEarnings:      AccountTypeEquity,
	SubtypeUnrestrictedNetAssets: AccountTypeEquity,
	SubtypeRestrictedNetAssets:   AccountTypeEquity,
	SubtypeEndowmentNetAssets:    AccountTypeEquity,

	SubtypeIncome:      AccountTypeIncome,
	SubtypeOtherIncome: AccountTypeIncome,

	SubtypeCostOfGoodsSold: AccountTypeExpense,
	SubtypeExpense:         AccountTypeExpense,
	SubtypeOtherExpense:    AccountTypeExpense,
}

var validSubtypeList = func() string {
	values := make([]string, len(allSubtypes))
	for i, subtype := range allSubtypes {
		values[i] = string(subtype)
	}
	return strings.Join(values, ", ")
}()

// Valid reports whether s is one of the LineLedger account subtypes.
func (s Subtype) Valid() bool {
	_, ok := subtypeTypes[s]
	return ok
}

// AccountType returns the account class for s, or "" when s is not a known
// LineLedger subtype.
func (s Subtype) AccountType() AccountType {
	return subtypeTypes[s]
}

// ParseSubtype normalizes a LineLedger template subtype. It matches the
// importer, which lower-cases the cell before looking it up.
func ParseSubtype(value string) (Subtype, bool) {
	subtype := Subtype(strings.ToLower(strings.TrimSpace(value)))
	_, ok := subtypeTypes[subtype]
	return subtype, ok
}

// SubtypeForQuickBooksType maps a native QuickBooks account type to the closest
// LineLedger subtype. It accepts both report labels ("Other Current Asset") and
// IIF type codes ("OCASSET"). Like AccountSubtype::fromQuickBooksType(), an
// unrecognised non-empty value falls back to other_asset.
func SubtypeForQuickBooksType(value string) Subtype {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "bank":
		return SubtypeBank
	case "accounts receivable", "ar":
		return SubtypeAccountsReceivable
	case "other current asset", "ocasset":
		return SubtypeCurrentAsset
	case "fixed asset", "fixasset":
		return SubtypeFixedAsset
	case "other asset", "oasset":
		return SubtypeOtherAsset
	case "accounts payable", "ap":
		return SubtypeAccountsPayable
	case "credit card", "ccard":
		return SubtypeCreditCard
	case "other current liability", "ocliab":
		return SubtypeCurrentLiability
	case "long term liability", "ltliab":
		return SubtypeLongTermLiability
	case "equity":
		return SubtypeEquity
	case "income", "inc":
		return SubtypeIncome
	case "other income", "exinc":
		return SubtypeOtherIncome
	case "cost of goods sold", "cogs":
		return SubtypeCostOfGoodsSold
	case "expense", "exp":
		return SubtypeExpense
	case "other expense", "exexp":
		return SubtypeOtherExpense
	default:
		return SubtypeOtherAsset
	}
}
