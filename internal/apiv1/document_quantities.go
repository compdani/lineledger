package apiv1

import (
	"encoding/json"
	"math/big"
	"strings"

	"github.com/compdani/lineledger/internal/ledger"
)

func positiveDocumentQuantity(raw json.RawMessage, field string, fields map[string][]string) string {
	text, present := creditMemoQuantityText(raw)
	if !present {
		fields[field] = []string{ledger.FormatCreditMemoQuantityMessage(field, "required")}
		return ""
	}
	if len(text) > 64 || !stockQuantityNumber.MatchString(text) {
		fields[field] = []string{ledger.FormatCreditMemoQuantityMessage(field, "number")}
		return ""
	}
	quantity, ok := new(big.Rat).SetString(text)
	switch {
	case !ok:
		fields[field] = []string{ledger.FormatCreditMemoQuantityMessage(field, "number")}
	case quantity.Sign() <= 0:
		fields[field] = []string{"The " + field + " field must be greater than 0."}
	case quantity.Cmp(big.NewRat(1000000, 1)) > 0:
		fields[field] = []string{ledger.FormatCreditMemoQuantityMessage(field, "max")}
	default:
		return quantity.FloatString(4)
	}
	return ""
}

// A previously saved invoice or bill may contain a plain decimal with fewer
// than four decimal places. Reads use the same fixed precision as new writes.
func formatStoredDocumentQuantity(raw string) string {
	if quantity, ok := new(big.Rat).SetString(strings.TrimSpace(raw)); ok {
		return quantity.FloatString(4)
	}
	return raw
}
