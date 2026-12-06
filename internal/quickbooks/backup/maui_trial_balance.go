package backup

import (
	"context"
	"maps"
	"slices"
	"strings"
	"time"
)

const mauiTrialBalanceRows = 80 // Account ID order. Totals include every nonzero account.

// MAUITrialBalance is a read-only net of native postings. It does not post,
// mutate company data, or apply a company GUID or a date cutoff. Dates are
// the posting dates of included groups. Verified NONPOSTING groups are left
// out entirely. Supplemental inventory cost is applied once, to the item
// asset and cost accounts; the direct asset amount stays in the journal line.
type MAUITrialBalance struct {
	AccountCount             int                   `json:"account_count"`
	DebitCents               int64                 `json:"debit_cents,string"`
	CreditCents              int64                 `json:"credit_cents,string"`
	IncludedGroups           int                   `json:"included_groups"`
	IncludedSplits           int                   `json:"included_splits"`
	ExcludedNonpostingGroups int                   `json:"excluded_nonposting_groups"`
	ZeroOnlyGroups           int                   `json:"zero_only_groups"`
	AmbiguousGroups          int                   `json:"ambiguous_groups"`
	UnresolvedAccounts       int                   `json:"unresolved_accounts"`
	UnresolvedAmounts        int                   `json:"unresolved_amounts"`
	UnresolvedSupplemental   int                   `json:"unresolved_supplemental"`
	SupplementalPairs        int                   `json:"supplemental_pairs"`
	SupplementalAssetCents   int64                 `json:"supplemental_asset_cents,string"`
	SupplementalCOGSCents    int64                 `json:"supplemental_cogs_cents,string"`
	CandidateRecords         int                   `json:"candidate_records"`
	OpaqueRecords            int                   `json:"opaque_records"`
	InvalidRecords           int                   `json:"invalid_records"`
	DecodedGroups            int                   `json:"decoded_groups"`
	EarliestDate             string                `json:"earliest_date,omitempty"`
	LatestDate               string                `json:"latest_date,omitempty"`
	Limited                  bool                  `json:"limited,omitempty"`
	InventoryLimited         bool                  `json:"inventory_limited,omitempty"`
	TotalsWithheld           bool                  `json:"totals_withheld,omitempty"`
	SupplementalUnverified   bool                  `json:"supplemental_unverified,omitempty"`
	Incomplete               bool                  `json:"incomplete"`
	Balanced                 bool                  `json:"balanced"`
	ProjectionComplete       bool                  `json:"projection_complete"`
	SamplesOmitted           bool                  `json:"samples_omitted,omitempty"`
	Rows                     []MAUITrialBalanceRow `json:"rows,omitempty"`
}

// MAUITrialBalanceRow is one native account with a nonzero net. A positive
// net is a debit. A negative net is a credit.
type MAUITrialBalanceRow struct {
	AccountID   uint32 `json:"account_id"`
	Number      string `json:"number,omitempty"`
	Name        string `json:"name,omitempty"`
	FullName    string `json:"full_name,omitempty"`
	NativeType  string `json:"native_type,omitempty"`
	DebitCents  int64  `json:"debit_cents,string"`
	CreditCents int64  `json:"credit_cents,string"`
}

// mauiTrialProbe receives every journal chain walkGroup accepts. Sampling
// does not drop a group from the projection.
type mauiTrialProbe struct {
	accepted map[uint32]string
}

func (p *mauiTrialProbe) observeGroup(id uint32, classification string) {
	if p.accepted == nil {
		p.accepted = make(map[uint32]string)
	}
	p.accepted[id] = classification
}

type trialChain struct {
	date            uint32
	nonposting      bool
	unknownAccounts int
	missingAmounts  int
	net             int64
	nonzero         bool
	lines           []trialLine
}

type trialLine struct {
	account uint32
	cents   int64
}

// finish aggregates accepted chains. A nil inventory probe means supplemental
// pairs were not scanned. Journal limits discard the split index, so totals
// are withheld instead of reported as zero.
func (p *mauiTrialProbe) finish(ctx context.Context, accounts []MAUIAccount, journal *mauiJournalProbe, inventory *mauiInventoryProbe) (*MAUITrialBalance, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if journal == nil {
		return nil, nil
	}
	coverage := journal.preview.Splits
	if coverage.CandidateRecords+coverage.OpaqueRecords == 0 && len(journal.groups) == 0 && len(p.accepted) == 0 {
		return nil, nil
	}
	report := &MAUITrialBalance{
		CandidateRecords: coverage.CandidateRecords,
		OpaqueRecords:    coverage.OpaqueRecords,
		InvalidRecords:   coverage.InvalidRecords,
		DecodedGroups:    coverage.DecodedGroups,
		Limited:          coverage.Limited,
	}
	if coverage.Limited {
		report.TotalsWithheld = true
		report.finishStatus(inventory)
		return report, ctx.Err()
	}
	if journal.splits == nil {
		journal.splits = map[uint32]mauiSplit{}
	}
	byID := make(map[uint32]MAUIAccount, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}
	nets := make(map[uint32]int64)
	included := make(map[uint32]bool)
	for _, id := range slices.Sorted(maps.Keys(journal.groups)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if _, ok := p.accepted[id]; !ok {
			report.AmbiguousGroups++
			continue
		}
		chain, ok := journal.readTrialChain(ctx, id, journal.groups[id].count, byID)
		if !ok {
			report.AmbiguousGroups++
			continue
		}
		if chain.nonposting {
			report.ExcludedNonpostingGroups++
			continue
		}
		// An account split with no amount field is counted, but the known
		// amounts still post when they balance. Unknown accounts and an
		// unbalanced remainder stay out of the projection.
		if chain.unknownAccounts > 0 || chain.net != 0 {
			report.AmbiguousGroups++
			report.UnresolvedAccounts += chain.unknownAccounts
			report.UnresolvedAmounts += chain.missingAmounts
			continue
		}
		report.UnresolvedAmounts += chain.missingAmounts
		if !chain.nonzero {
			report.ZeroOnlyGroups++
			continue
		}
		report.IncludedGroups++
		for _, line := range chain.lines {
			if line.cents == 0 {
				continue
			}
			nets[line.account] += line.cents
			report.IncludedSplits++
		}
		included[id] = true
		if when, ok := mauiDate(chain.date); ok {
			day := when.Format(time.DateOnly)
			if report.EarliestDate == "" || day < report.EarliestDate {
				report.EarliestDate = day
			}
			if day > report.LatestDate {
				report.LatestDate = day
			}
		}
	}
	if err := p.addSupplemental(ctx, report, nets, byID, journal, inventory, included); err != nil {
		return nil, err
	}
	ids := slices.Sorted(maps.Keys(nets))
	rows := make([]MAUITrialBalanceRow, 0, min(len(ids), mauiTrialBalanceRows))
	for _, id := range ids {
		net := nets[id]
		if net == 0 {
			continue
		}
		account := byID[id]
		row := MAUITrialBalanceRow{
			AccountID: uint32(id), Number: account.Number, Name: account.Name,
			FullName: mauiAccountPath(byID, id), NativeType: account.NativeType(),
		}
		if net > 0 {
			row.DebitCents = net
			report.DebitCents += net
		} else {
			row.CreditCents = -net
			report.CreditCents += -net
		}
		report.AccountCount++
		if len(rows) < mauiTrialBalanceRows {
			rows = append(rows, row)
		}
	}
	if len(rows) > 0 {
		report.Rows = rows
	}
	report.SamplesOmitted = report.AccountCount > len(report.Rows)
	report.finishStatus(inventory)
	return report, ctx.Err()
}

func (p *mauiTrialProbe) addSupplemental(ctx context.Context, report *MAUITrialBalance, nets map[uint32]int64, accounts map[uint32]MAUIAccount, journal *mauiJournalProbe, inventory *mauiInventoryProbe, included map[uint32]bool) error {
	if inventory == nil {
		report.SupplementalUnverified = true
		return nil
	}
	if inventory.limited {
		report.InventoryLimited = true
	}
	for _, id := range slices.Sorted(maps.Keys(inventory.companions)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		record := inventory.companions[id]
		split, splitFound := journal.splits[id]
		if record.conflict || !record.valid || !splitFound {
			if record.split.AssetCents != 0 || record.conflict {
				report.UnresolvedSupplemental++
			}
			continue
		}
		if !included[split.group] {
			// NONPOSTING groups are a verified exclusion. A cost on any
			// other omitted group is still missing from the projection.
			if p.accepted[split.group] != "nonposting" && record.split.AssetCents != 0 {
				report.UnresolvedSupplemental++
			}
			continue
		}
		list, found := inventory.items[record.itemID]
		if !found || !list.inventory || list.conflict || list.item.ID == 0 {
			if record.split.AssetCents != 0 {
				report.UnresolvedSupplemental++
			}
			continue
		}
		movement, ok := resolveMAUIInventoryMovement(list.item, record.split, split, "posting_candidate")
		if !ok || movement.SupplementalCents == 0 {
			if record.split.AssetCents != 0 {
				report.UnresolvedSupplemental++
			}
			continue
		}
		if !supplementalAccountsPost(accounts, movement.AssetAccount, movement.COGSAccount) {
			report.UnresolvedSupplemental++
			continue
		}
		nets[uint32(movement.AssetAccount)] += movement.SupplementalCents
		nets[uint32(movement.COGSAccount)] -= movement.SupplementalCents
		report.SupplementalPairs++
		report.SupplementalAssetCents += movement.SupplementalCents
		report.SupplementalCOGSCents -= movement.SupplementalCents
	}
	return nil
}

func mauiAccountPath(accounts map[uint32]MAUIAccount, id uint32) string {
	var names []string
	seen := make(map[uint32]bool)
	for id != 0 && !seen[id] && len(names) < maxChartDepth {
		seen[id] = true
		account, found := accounts[id]
		if !found {
			break
		}
		names = append(names, account.Name)
		id = uint32(account.ParentID)
	}
	slices.Reverse(names)
	return strings.Join(names, ":")
}

func supplementalAccountsPost(accounts map[uint32]MAUIAccount, ids ...uint16) bool {
	for _, id := range ids {
		account, found := accounts[uint32(id)]
		native := account.NativeType()
		if id == 0 || !found || native == "" || native == "NONPOSTING" {
			return false
		}
	}
	return true
}

func (report *MAUITrialBalance) finishStatus(inventory *mauiInventoryProbe) {
	if inventory != nil && inventory.limited {
		report.InventoryLimited = true
	}
	// Verified NONPOSTING groups and explicit zero-only groups are classified.
	// Opaque transaction frames, account splits without an amount field, an
	// unbalanced chain, an unknown account, a rejected record, or an unresolved
	// supplemental pair leave the projection incomplete.
	report.Incomplete = report.Limited || report.TotalsWithheld || report.InvalidRecords != 0 ||
		report.OpaqueRecords != 0 || report.AmbiguousGroups != 0 || report.UnresolvedAccounts != 0 ||
		report.UnresolvedAmounts != 0 || report.UnresolvedSupplemental != 0 ||
		report.InventoryLimited || report.SupplementalUnverified
	report.Balanced = report.DebitCents == report.CreditCents
	report.ProjectionComplete = report.Balanced && !report.Incomplete && !report.TotalsWithheld
}

func (p *mauiJournalProbe) readTrialChain(ctx context.Context, id uint32, count int, accounts map[uint32]MAUIAccount) (trialChain, bool) {
	chain := trialChain{date: p.splits[id+1].date}
	next := id + 1
	for index := range count {
		if index%256 == 0 && ctx.Err() != nil {
			return trialChain{}, false
		}
		split, present := p.splits[next]
		if !present || split.group != id || split.date != chain.date {
			return trialChain{}, false
		}
		next = split.next
		if split.AccountID == 0 {
			continue
		}
		native := ""
		if account, found := accounts[uint32(split.AccountID)]; found {
			native = account.NativeType()
		}
		switch native {
		case "NONPOSTING":
			chain.nonposting = true
		case "":
			chain.unknownAccounts++
		}
		if split.Cents == nil {
			chain.missingAmounts++
			continue
		}
		if *split.Cents != 0 {
			chain.nonzero = true
		}
		chain.net += *split.Cents
		chain.lines = append(chain.lines, trialLine{account: uint32(split.AccountID), cents: *split.Cents})
	}
	if next != 0 {
		return trialChain{}, false
	}
	if _, ok := mauiDate(chain.date); !ok {
		return trialChain{}, false
	}
	return chain, true
}
