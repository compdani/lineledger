package web

import "github.com/compdani/lineledger/internal/ledger"

// laravelListStatus translates the status name a Laravel list page offers to
// the value this port stores. Laravel names a tax return's unsigned state
// "draft" and its discarded state "void"; this port stores "prepared" and
// "voided". Bills, invoices, credit memos and pay runs likewise store
// "voided" while Laravel names the filter "void". Every other list status is
// already identical, and an unknown value is left alone so the caller's own
// filter semantics stay unchanged.
func laravelListStatus(collection, status string) string {
	switch collection {
	case ledger.CollectionTaxReturns:
		switch status {
		case "draft":
			return "prepared"
		case "void":
			return "voided"
		}
	case ledger.CollectionPayRuns, ledger.CollectionBills, ledger.CollectionInvoices, ledger.CollectionCreditMemos:
		if status == "void" {
			return "voided"
		}
	}
	return status
}
