package ledger

import (
	"fmt"
	"math/big"
)

func reversalIntegrityIssues(entries map[string]integrityEntry, lines []integrityLine) []IntegrityIssue {
	type foreignKey struct {
		accountID string
		currency  string
	}
	foreignByEntry := make(map[string]map[foreignKey]*big.Int)
	for _, line := range lines {
		entry := entries[line.entryID]
		if !entry.posted || (entry.reversedBy == "" && entry.reverses == "") || line.currency == "" {
			continue
		}
		debit, debitOK := parseCanonicalCents(line.foreignDebitText, false)
		credit, creditOK := parseCanonicalCents(line.foreignCreditText, false)
		key := foreignKey{line.accountID, line.currency}
		if foreignByEntry[line.entryID] == nil {
			foreignByEntry[line.entryID] = make(map[foreignKey]*big.Int)
		}
		sums := foreignByEntry[line.entryID]
		existing, tracked := sums[key]
		switch {
		case !debitOK || !creditOK:
			sums[key] = nil
		case !tracked:
			sums[key] = debit.Sub(debit, credit)
		case existing != nil:
			existing.Add(existing, debit.Sub(debit, credit))
		}
	}

	var issues []IntegrityIssue
	linkIssue := func(entry integrityEntry, field, related string) {
		record := entryRef(entry, field)
		record.ReferenceID = related
		issues = append(issues, IntegrityIssue{
			Code: IssueReversalLink, Message: fmt.Sprintf("journal %d has an invalid posted reversal link", entry.publicID),
			Records: []RecordRef{record},
		})
	}
	for _, original := range entries {
		if original.reverses != "" && original.posted {
			parent := entries[original.reverses]
			if !parent.posted || parent.id == original.id || parent.reversedBy != original.id {
				linkIssue(original, "reverses_entry", original.reverses)
			}
		}
		if original.reversedBy == "" {
			continue
		}
		reversal := entries[original.reversedBy]
		if !original.posted || !reversal.posted || original.id == reversal.id || reversal.reverses != original.id {
			linkIssue(original, "reversed_by_entry", original.reversedBy)
			continue
		}
		sums := make(map[foreignKey]*big.Int)
		for _, entry := range []integrityEntry{original, reversal} {
			for key, amount := range foreignByEntry[entry.id] {
				existing, tracked := sums[key]
				switch {
				case amount == nil:
					sums[key] = nil
				case !tracked:
					sums[key] = new(big.Int).Set(amount)
				case existing != nil:
					existing.Add(existing, amount)
				}
			}
		}
		for _, amount := range sums {
			if amount == nil || amount.Sign() != 0 {
				issues = append(issues, IntegrityIssue{
					Code:    IssueReversalForeignBalance,
					Message: fmt.Sprintf("journal %d and its reversal %d do not cancel in foreign units by account and currency", original.publicID, reversal.publicID),
					Records: []RecordRef{entryRef(original, "reversed_by_entry"), entryRef(reversal, "reverses_entry")},
				})
				break
			}
		}
	}
	return issues
}
