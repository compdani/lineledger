package apiv1

import (
	"encoding/json"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/ledger"
)

type documentReference struct {
	field, collection, filter string
	id                        int64
}

func validateDocumentReferences(app core.App, company string, lines []ledger.DocumentLineInput, refs ...documentReference) error {
	for i, line := range lines {
		prefix := fmt.Sprintf("lines.%d.", i)
		refs = append(refs,
			documentReference{prefix + "account_id", ledger.CollectionAccounts, "deleted_at = ''", line.AccountID},
			documentReference{prefix + "item_id", ledger.CollectionItems, "deleted_at = ''", line.ItemID},
			documentReference{prefix + "tax_code_id", ledger.CollectionTaxCodes, "", line.TaxCodeID},
			documentReference{prefix + "secondary_tax_code_id", ledger.CollectionTaxCodes, "", line.SecondaryTaxCodeID},
		)
	}
	type referenceKey struct {
		collection, filter string
		id                 int64
	}
	checked := make(map[referenceKey]bool)
	fields := map[string][]string{}
	for _, ref := range refs {
		if ref.id == 0 {
			continue
		}
		key := referenceKey{ref.collection, ref.filter, ref.id}
		valid, seen := checked[key]
		if !seen {
			var err error
			valid, err = itemOwnedID(app, ref.collection, company, ref.id, ref.filter)
			if err != nil {
				return err
			}
			checked[key] = valid
		}
		if !valid {
			label := strings.ReplaceAll(ref.field, "_", " ")
			fields[ref.field] = []string{"The selected " + label + " is invalid."}
		}
	}
	if len(fields) != 0 {
		return &validationError{fields}
	}
	return nil
}

func documentLinePrice(raw json.RawMessage, prefix string, minimum int64, fields map[string][]string) ledger.Cents {
	price, present, message := itemOptionalInteger(raw, "unit price cents", minimum, 999999999999)
	if message == "" && !present {
		message = "The " + prefix + ".unit_price_cents field is required."
	}
	itemReject(fields, prefix+".unit_price_cents", message)
	return ledger.Cents(price)
}

func validateDocumentDate(raw, field string, required bool, fields map[string][]string) string {
	label := strings.ReplaceAll(field, "_", " ")
	if strings.TrimSpace(raw) == "" {
		if required {
			itemReject(fields, field, "The "+label+" field is required.")
		}
		return ""
	}
	date, valid := parseJournalDate(raw)
	if !valid {
		itemReject(fields, field, "The "+label+" field must be a valid date.")
	}
	return date
}
