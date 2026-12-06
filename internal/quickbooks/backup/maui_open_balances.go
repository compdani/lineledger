package backup

import (
	"context"
	"maps"
	"slices"
	"time"
)

const (
	mauiOpenDocumentSamples = 50 // Per side, in native group ID order.
	mauiOpenCreditSamples   = 12
)

// MAUIOpenBalances models the backup snapshot from supported postings and links.
// Opaque or rejected records can change the balances in other QuickBooks profiles.
type MAUIOpenBalances struct {
	Provisional         bool          `json:"provisional"`
	Receivables         *MAUIOpenSide `json:"receivables,omitempty"`
	Payables            *MAUIOpenSide `json:"payables,omitempty"`
	Limited             bool          `json:"limited,omitempty"`
	SamplesOmitted      bool          `json:"samples_omitted,omitempty"`
	RejectedChains      int           `json:"rejected_chains"`
	UnresolvedChains    int           `json:"unresolved_chains"`
	NonpostingChains    int           `json:"nonposting_chains"`
	OpaqueSplitRecords  int           `json:"opaque_split_records"`
	RejectedLinkRecords int           `json:"rejected_link_records"`
	OpaqueLinkRecords   int           `json:"opaque_link_records"`
	UnclassifiedPairs   int           `json:"unclassified_pairs"`
}

type MAUIOpenSide struct {
	DocumentCount             int           `json:"document_count"`
	OpenCents                 int64         `json:"open_cents,string"`
	CreditCount               int           `json:"credit_count"`
	UnappliedCents            int64         `json:"unapplied_cents,string"`
	AmbiguousAccountGroups    int           `json:"ambiguous_account_groups"`
	AmbiguousPartyGroups      int           `json:"ambiguous_party_groups"`
	InconsistentBalanceGroups int           `json:"inconsistent_balance_groups"`
	GroupsWithUnresolvedLinks int           `json:"groups_with_unresolved_links"`
	Documents                 []MAUIOpenRow `json:"documents,omitempty"`
	Unapplied                 []MAUIOpenRow `json:"unapplied,omitempty"`
	// Every open document and unapplied credit, in native group ID order.
	// The report keeps only samples; these lists are staged with the
	// transaction history so the open items can be imported.
	AllDocuments []MAUIOpenRow `json:"-"`
	AllUnapplied []MAUIOpenRow `json:"-"`
}

type MAUIOpenRow struct {
	GroupID            uint32 `json:"group_id"`
	ControlSplitID     uint32 `json:"control_split_id"`
	AccountID          uint16 `json:"account_id"`
	AccountNumber      string `json:"account_number,omitempty"`
	AccountName        string `json:"account_name,omitempty"`
	PartyID            uint16 `json:"party_id"`
	PartyName          string `json:"party_name,omitempty"`
	Date               string `json:"date"`
	DueDate            string `json:"due_date,omitempty"`
	Reference          string `json:"reference,omitempty"`
	OriginalCents      int64  `json:"original_cents,string"`
	BalanceCents       int64  `json:"balance_cents,string"`
	HasUnresolvedLinks bool   `json:"has_unresolved_links,omitempty"`
}

type mauiOpenProbe struct {
	accountSides map[uint16]int
	accounts     map[uint16]MAUIAccount
	paths        map[uint16]string
	contacts     map[uint32]MAUIContactPreview
	groups       map[uint32]*mauiOpenGroup
	sides        [2]*MAUIOpenSide
	applications [][2]uint32
}

type mauiOpenGroup struct {
	side               int
	control            mauiSplit
	party              uint16
	gross              int64
	delta              int64
	hasUnresolvedLinks bool
}

func newMAUIOpenProbe(accounts []MAUIAccount, contacts map[uint32]MAUIContactPreview) *mauiOpenProbe {
	p := &mauiOpenProbe{
		accountSides: make(map[uint16]int),
		accounts:     make(map[uint16]MAUIAccount),
		paths:        make(map[uint16]string),
		contacts:     contacts,
		groups:       make(map[uint32]*mauiOpenGroup),
	}
	byID := make(map[uint32]MAUIAccount, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}
	for _, account := range accounts {
		// Tag 0x31 references accounts with a two-byte ID.
		if account.ID == 0 || account.ID > 0xffff {
			continue
		}
		side := 0
		switch account.NativeType() {
		case "AR":
		case "AP":
			side = 1
		default:
			continue
		}
		p.accountSides[uint16(account.ID)] = side
		p.accounts[uint16(account.ID)] = account
		p.paths[uint16(account.ID)] = mauiAccountPath(byID, account.ID)
		if p.sides[side] == nil {
			p.sides[side] = &MAUIOpenSide{}
		}
	}
	return p
}

func (p *mauiOpenProbe) observeGroup(splits map[uint32]mauiSplit, id uint32, classification string) {
	if len(p.accountSides) == 0 || classification == "nonposting" {
		return
	}
	head := splits[id+1]
	var control mauiSplit
	var counts [2]int
	for split := head; ; split = splits[split.next] {
		if side, found := p.accountSides[split.AccountID]; found {
			counts[side]++
			control = split
		}
		if split.next == 0 {
			break
		}
	}
	if counts[0]+counts[1] == 0 {
		return
	}
	if classification != "posting_candidate" || counts[0]+counts[1] != 1 || control.Cents == nil {
		for side, count := range counts {
			if count != 0 {
				p.sides[side].AmbiguousAccountGroups++
			}
		}
		return
	}
	if *control.Cents == 0 {
		return
	}
	side := p.accountSides[control.AccountID]
	// The tag-31 head and control posting identify the party. Other splits
	// can carry an unrelated name (for example an item or expense split).
	party := control.party
	if party == 0 {
		party = head.party
	}
	role := p.contacts[uint32(party)].Role
	if party == 0 || (head.party != 0 && head.party != party) ||
		(role != "" && ((side == 0 && role != "customer" && role != "job") || (side == 1 && role != "vendor"))) {
		p.sides[side].AmbiguousPartyGroups++
		return
	}
	gross := *control.Cents
	if side == 1 {
		gross = -gross // Native AP credits increase what is owed.
	}
	p.groups[id] = &mauiOpenGroup{side: side, control: control, party: party, gross: gross}
}

func (p *mauiOpenProbe) flagLink(link mauiLink) {
	for _, group := range [2]uint32{link.leftGroup, link.rightGroup} {
		if entry := p.groups[group]; entry != nil {
			entry.hasUnresolvedLinks = true
		}
	}
}

func (p *mauiOpenProbe) observeApplication(link mauiLink, cents int64) {
	document, related := p.groups[link.leftGroup], p.groups[link.rightGroup]
	side := 1
	if link.kind == 4 {
		side = 0
	}
	// The left split can be an item or expense split. Its group's control
	// posting supplies the document amount. The right split directly
	// references the payment or credit control posting in the verified profile.
	if document == nil || related == nil || document.side != side || related.side != side ||
		document.gross <= 0 || related.gross >= 0 || document.party != related.party ||
		document.control.AccountID != related.control.AccountID || related.control.ID != link.rightSplit {
		p.flagLink(link)
		return
	}
	// Direction zero supplies the same signed delta to both AR and AP
	// documents. The source takes the opposite delta to track unapplied value.
	document.delta += cents
	related.delta -= cents
	p.applications = append(p.applications, [2]uint32{link.leftGroup, link.rightGroup})
}

func (p *mauiOpenProbe) finish(ctx context.Context, journal *MAUIJournalPreview, groupCount int) (*MAUIOpenBalances, error) {
	splits, links := journal.Splits, journal.Applications
	if len(p.accountSides) == 0 && !splits.Limited && !links.Limited {
		return nil, nil
	}
	result := &MAUIOpenBalances{
		Provisional:         true,
		Limited:             splits.Limited || links.Limited,
		UnresolvedChains:    splits.UnresolvedGroups,
		NonpostingChains:    splits.NonpostingGroups,
		OpaqueSplitRecords:  splits.OpaqueRecords,
		RejectedLinkRecords: links.InvalidRecords,
		OpaqueLinkRecords:   links.OpaqueRecords,
		UnclassifiedPairs:   links.UnclassifiedPairs,
	}
	if !splits.Limited {
		result.RejectedChains = groupCount - splits.DecodedGroups
	}
	if result.Limited || splits.DecodedGroups == 0 {
		return result, nil
	}
	result.Receivables, result.Payables = p.sides[0], p.sides[1]
	for _, ids := range p.applications {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		document, related := p.groups[ids[0]], p.groups[ids[1]]
		if !document.consistent() || !related.consistent() {
			document.hasUnresolvedLinks, related.hasUnresolvedLinks = true, true
		}
	}
	for _, id := range slices.Sorted(maps.Keys(p.groups)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		group := p.groups[id]
		side := p.sides[group.side]
		if group.hasUnresolvedLinks {
			side.GroupsWithUnresolvedLinks++
		}
		balance := group.gross + group.delta
		if !group.consistent() {
			side.InconsistentBalanceGroups++
			continue
		}
		if balance > 0 {
			side.DocumentCount++
			side.OpenCents += balance
			row := p.row(id, group, balance)
			side.AllDocuments = append(side.AllDocuments, row)
			if len(side.Documents) < mauiOpenDocumentSamples {
				side.Documents = append(side.Documents, row)
			}
		} else if balance < 0 {
			side.CreditCount++
			side.UnappliedCents += balance
			row := p.row(id, group, balance)
			side.AllUnapplied = append(side.AllUnapplied, row)
			if len(side.Unapplied) < mauiOpenCreditSamples {
				side.Unapplied = append(side.Unapplied, row)
			}
		}
	}
	return result, ctx.Err()
}

func (g *mauiOpenGroup) consistent() bool {
	balance := g.gross + g.delta
	return min(0, g.gross) <= balance && balance <= max(0, g.gross)
}

func (p *mauiOpenProbe) row(id uint32, group *mauiOpenGroup, balance int64) MAUIOpenRow {
	control := group.control
	date, _ := mauiDate(control.date)
	return MAUIOpenRow{
		GroupID: id, ControlSplitID: control.ID, AccountID: control.AccountID,
		AccountNumber: p.accounts[control.AccountID].Number, AccountName: p.paths[control.AccountID], PartyID: group.party,
		PartyName: p.contacts[uint32(group.party)].Name, Date: date.Format(time.DateOnly),
		DueDate: control.DueDate, Reference: control.Reference, OriginalCents: group.gross,
		BalanceCents: balance, HasUnresolvedLinks: group.hasUnresolvedLinks,
	}
}
