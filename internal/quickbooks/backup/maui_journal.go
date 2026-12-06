package backup

import (
	"bytes"
	"context"
	"encoding/binary"
	"maps"
	"slices"
	"time"
)

const (
	maxMAUIJournalRecords   = 100_000 // Per record family.
	mauiJournalGroupSamples = 8       // Per classification.
	mauiJournalSplitSamples = 8       // Per sampled group.
	mauiApplicationSamples  = 12      // Per verified kind.
)

type MAUIJournalPreview struct {
	Splits         MAUISplitCoverage       `json:"splits"`
	Applications   MAUIApplicationCoverage `json:"applications"`
	Documents      *MAUIDocumentCoverage   `json:"documents,omitempty"`
	SamplesOmitted bool                    `json:"samples_omitted,omitempty"`
}

type MAUISplitCoverage struct {
	CandidateRecords int                `json:"candidate_records"`
	OpaqueRecords    int                `json:"opaque_records"`
	InvalidRecords   int                `json:"invalid_records"`
	DecodedSplits    int                `json:"decoded_splits"`
	DecodedGroups    int                `json:"decoded_groups"`
	PostingGroups    int                `json:"posting_groups"`
	NonpostingGroups int                `json:"nonposting_groups"`
	UnresolvedGroups int                `json:"unresolved_groups"`
	Limited          bool               `json:"limited,omitempty"`
	Groups           []MAUIJournalGroup `json:"groups,omitempty"`
}

type MAUIJournalGroup struct {
	ID             uint32             `json:"id"`
	Date           string             `json:"date"`
	Classification string             `json:"classification"`
	JournalNumber  string             `json:"journal_number,omitempty"`
	DocumentType   string             `json:"document_type,omitempty"`
	Settlement     string             `json:"settlement,omitempty"`
	SplitCount     int                `json:"split_count"`
	Splits         []MAUIJournalSplit `json:"splits"`
}

// MAUIDocumentCoverage counts native Journal numbers and document kinds.
// A number is matched only when one header, one group, and one number agree
// on the validated posting date. Kinds without a verified Journal label, and
// settlement outside invoices and bills, stay in the diagnostic counts.
type MAUIDocumentCoverage struct {
	DecodedHeaders int  `json:"decoded_headers"`
	Matched        int  `json:"matched"`
	Rejected       int  `json:"rejected"`
	UnknownKinds   int  `json:"unknown_kinds"`
	Limited        bool `json:"limited,omitempty"`
}

type MAUIJournalSplit struct {
	ID                uint32 `json:"id"`
	AccountID         uint16 `json:"account_id,omitempty"`
	AccountName       string `json:"account_name,omitempty"`
	AccountNativeType string `json:"account_native_type,omitempty"`
	Cents             *int64 `json:"cents,omitempty"`
	Reference         string `json:"reference,omitempty"`
	Memo              string `json:"memo,omitempty"`
	DueDate           string `json:"due_date,omitempty"`
}

type MAUIApplicationCoverage struct {
	CandidateRecords   int               `json:"candidate_records"`
	OpaqueRecords      int               `json:"opaque_records"`
	InvalidRecords     int               `json:"invalid_records"`
	ReciprocalPairs    int               `json:"reciprocal_pairs"`
	UnclassifiedPairs  int               `json:"unclassified_pairs"`
	SupplementalPairs  int               `json:"supplemental_pairs,omitempty"`
	ReceivablePayments int               `json:"receivable_payments"`
	PayablePayments    int               `json:"payable_payments"`
	VendorCredits      int               `json:"vendor_credits"`
	Samples            []MAUIApplication `json:"samples,omitempty"`
	Limited            bool              `json:"limited,omitempty"`
}

type MAUIApplication struct {
	ID            uint32 `json:"id"`
	ReciprocalID  uint32 `json:"reciprocal_id"`
	Kind          string `json:"kind"`
	DocumentGroup uint32 `json:"document_group_id"`
	DocumentSplit uint32 `json:"document_split_id"`
	RelatedGroup  uint32 `json:"related_group_id"`
	RelatedSplit  uint32 `json:"related_split_id"`
	Cents         int64  `json:"cents"`
	Date          string `json:"date"`
}

type mauiJournalProbe struct {
	preview    MAUIJournalPreview
	fragments  map[uint32]*mauiSplitFragments
	splits     map[uint32]mauiSplit
	groups     map[uint32]mauiSplitGroup
	links      map[uint32]mauiLink
	inventory  *mauiInventoryProbe
	trial      *mauiTrialProbe
	docHeaders []mauiDocumentHeader
	docDecoded int
	docLimited bool
}

// A split longer than one frame, for example one with a long memo, starts in
// a frame marked 0x00 and continues in a frame marked 0x81 with the same ID.
// The XOR offset runs on across the join, and the joined record ends with
// the usual terminal marker.
type mauiSplitFragments struct {
	first []byte
	tails [][]byte
}

const maxMAUISplitFragments = 4096

type mauiSplitGroup struct {
	count   int
	invalid bool
}

type mauiSplit struct {
	MAUIJournalSplit
	group      uint32
	next       uint32
	date       uint32
	party      uint16
	flags      uint32
	hasFlags   bool
	kindSuffix []byte
}

type mauiLink struct {
	reciprocal            uint32
	leftGroup, rightGroup uint32
	leftSplit, rightSplit uint32
	amount                [6]byte
	date                  uint32
	kind, direction       byte
}

func (p *mauiJournalProbe) observe(row []byte) {
	if len(row) < 2 {
		return
	}
	switch row[1] {
	case 0x31:
		p.observeSplit(row)
	case 0x07:
		p.observeLink(row)
	case 0x08:
		p.observeDocument(row)
	}
}

func (p *mauiJournalProbe) observeDocument(row []byte) {
	header, ok := decodeMAUIDocumentHeader(row)
	if !ok {
		return
	}
	p.docDecoded++
	if p.docLimited {
		return
	}
	if p.docDecoded > maxMAUIJournalRecords {
		p.docLimited = true
		p.docHeaders = nil
		return
	}
	p.docHeaders = append(p.docHeaders, header)
}

func (p *mauiJournalProbe) observeSplit(row []byte) {
	if len(row) > 8 && (row[2] == 0 || row[2] == 0x81) {
		if p.holdSplitFragment(row) {
			return
		}
	}
	p.recordSplit(row)
}

// holdSplitFragment keeps a first or continuation frame until finish joins
// them. It reports false when the frame should be handled as before.
func (p *mauiJournalProbe) holdSplitFragment(row []byte) bool {
	if row[2] == 0 && (len(row) < 11 || !bytes.Equal(row[8:11], []byte{0x80, 0x80, 0x82})) {
		return false
	}
	if p.fragments == nil {
		p.fragments = make(map[uint32]*mauiSplitFragments)
	}
	id := binary.LittleEndian.Uint32(row[3:])
	parts := p.fragments[id]
	if parts == nil {
		if len(p.fragments) >= maxMAUISplitFragments {
			return false
		}
		parts = &mauiSplitFragments{}
		p.fragments[id] = parts
	}
	switch {
	case row[2] == 0x81 && len(parts.tails) < 8:
		parts.tails = append(parts.tails, bytes.Clone(row[8:]))
	case row[2] == 0 && parts.first == nil:
		parts.first = bytes.Clone(row)
	default:
		return false
	}
	return true
}

// joinSplitFragments records each held first frame, joined to the one
// continuation that completes it. A first frame without a unique completion
// is recorded as it is and stays invalid, as before. Unused continuations,
// such as short index frames, count as opaque records.
func (p *mauiJournalProbe) joinSplitFragments() {
	for _, id := range slices.Sorted(maps.Keys(p.fragments)) {
		parts := p.fragments[id]
		if parts.first == nil {
			p.preview.Splits.OpaqueRecords += len(parts.tails)
			continue
		}
		var joined []byte
		for _, tail := range parts.tails {
			candidate := append(slices.Clone(parts.first), tail...)
			candidate[2] = 0x80
			if _, valid := decodeMAUISplit(candidate); !valid {
				continue
			}
			if joined != nil {
				joined = nil
				break
			}
			joined = candidate
		}
		if joined == nil {
			p.preview.Splits.OpaqueRecords += len(parts.tails)
			p.recordSplit(parts.first)
			continue
		}
		p.preview.Splits.OpaqueRecords += len(parts.tails) - 1
		p.recordSplit(joined)
	}
	p.fragments = nil
}

func (p *mauiJournalProbe) recordSplit(row []byte) {
	report := &p.preview.Splits
	// Short frames and continuations without the group field have no
	// verified split identity in this profile.
	if len(row) < 11 || !bytes.Equal(row[8:11], []byte{0x80, 0x80, 0x82}) {
		report.OpaqueRecords++
		return
	}
	report.CandidateRecords++
	if report.CandidateRecords > maxMAUIJournalRecords {
		report.Limited = true
		p.splits, p.groups = nil, nil
		return
	}
	if p.splits == nil {
		p.splits = make(map[uint32]mauiSplit)
		p.groups = make(map[uint32]mauiSplitGroup)
	}
	split, valid := decodeMAUISplit(row)
	group := p.groups[split.group]
	group.count++
	group.invalid = group.invalid || !valid
	if previous, duplicate := p.splits[split.ID]; duplicate {
		other := p.groups[previous.group]
		other.invalid = true
		p.groups[previous.group] = other
		group.invalid = true
	}
	p.groups[split.group] = group
	p.splits[split.ID] = split
}

func decodeMAUISplit(row []byte) (mauiSplit, bool) {
	split := mauiSplit{MAUIJournalSplit: MAUIJournalSplit{ID: binary.LittleEndian.Uint32(row[3:])}}
	var scratch [248]byte // Maximum one-byte frame length, less the eight-byte prefix.
	var payload []byte
	if len(row)-8 > len(scratch) {
		payload = make([]byte, len(row)-8) // A joined split spans more than one frame.
	} else {
		payload = scratch[:len(row)-8]
	}
	for i, b := range row[8:] {
		payload[i] = b ^ (0x80 | byte(i&0x7f))
	}
	if len(payload) >= 7 {
		split.group = binary.LittleEndian.Uint32(payload[3:])
	}
	if len(payload) < 13 || split.ID == 0 || split.group == 0 || row[7] != 0 ||
		(row[2] != 0x80 && row[2] != 0) || binary.LittleEndian.Uint16(payload[7:]) != 2 {
		return split, false
	}
	if row[2] == 0x80 && !bytes.HasSuffix(payload, []byte{0xff, 0xff}) {
		return split, false
	}
	split.date = binary.LittleEndian.Uint32(payload[9:])
	if _, ok := mauiDate(split.date); !ok {
		return split, false
	}

	fields := payload[13:]
	previous := uint16(2)
	for len(fields) >= 2 {
		tag := binary.LittleEndian.Uint16(fields)
		fields = fields[2:]
		if tag <= previous {
			return split, false
		}
		if tag == 0xffff {
			return split, len(fields) == 0
		}
		if tag > 0x10 {
			// Later fields are opaque. A validated head may open this region
			// at field 0x11, 0x12, or 0x13. The kind stays with the head.
			if split.ID == split.group+1 {
				suffix := make([]byte, 2+len(fields))
				binary.LittleEndian.PutUint16(suffix, tag)
				copy(suffix[2:], fields)
				split.kindSuffix = suffix
			}
			return split, (tag == 0x11 || tag == 0x12 || tag == 0x13) && len(fields) > 2
		}
		previous = tag
		var width int
		switch tag {
		case 8, 10:
			width = bytes.IndexByte(fields, 0) + 1
			if width == 0 {
				return split, false
			}
		case 4, 5, 6, 14, 15:
			width = 2
		case 3, 9, 16:
			width = 4
		case 7, 11, 12, 13:
			width = 6
		}
		if width > len(fields) {
			return split, false
		}
		switch tag {
		case 3:
			split.flags = binary.LittleEndian.Uint32(fields)
			split.hasFlags = true
		case 4:
			split.AccountID = binary.LittleEndian.Uint16(fields)
		case 6:
			split.party = binary.LittleEndian.Uint16(fields)
		case 7:
			cents, ok := mauiCents(fields[:width])
			if !ok {
				return split, false
			}
			split.Cents = &cents
		case 8, 10:
			value := mauiText(fields[:width-1])
			if tag == 8 {
				split.Reference = value
			} else {
				split.Memo = value
			}
		case 9:
			split.next = binary.LittleEndian.Uint32(fields)
		case 16:
			value := binary.LittleEndian.Uint32(fields)
			if value != 0 {
				date, ok := mauiDate(value)
				if !ok {
					return split, false
				}
				split.DueDate = date.Format(time.DateOnly)
			}
		}
		fields = fields[width:]
	}
	return split, false
}

func mauiCents(field []byte) (int64, bool) {
	whole := int64(binary.LittleEndian.Uint32(field[2:]))
	fraction := int64(field[1])
	if fraction >= 100 {
		return 0, false
	}
	cents := whole*100 + fraction
	switch field[0] {
	case 0:
		return cents, true
	case 2:
		return -cents, true
	case 0x10:
		return 0, cents == 0
	default:
		return 0, false
	}
}

func mauiDate(field uint32) (time.Time, bool) {
	year, month, day := int(field>>16), time.Month(byte(field>>8)), int(byte(field))
	date := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	return date, year > 0 && year <= 9999 && date.Year() == year && date.Month() == month && date.Day() == day
}

func (p *mauiJournalProbe) observeLink(row []byte) {
	report := &p.preview.Applications
	if !mauiLinkClassifiableLength(len(row)) {
		report.OpaqueRecords++
		return
	}
	report.CandidateRecords++
	if report.CandidateRecords > maxMAUIJournalRecords {
		report.Limited = true
		p.links = nil
		return
	}
	id := binary.LittleEndian.Uint32(row[3:])
	if id == 0 {
		return
	}
	if p.links == nil {
		p.links = make(map[uint32]mauiLink)
	}
	if _, duplicate := p.links[id]; duplicate || row[2] != 0x80 {
		p.links[id] = mauiLink{}
		return
	}
	p.links[id] = mauiLink{
		reciprocal: binary.LittleEndian.Uint32(row[33:]),
		leftGroup:  binary.LittleEndian.Uint32(row[7:]),
		rightGroup: binary.LittleEndian.Uint32(row[19:]),
		leftSplit:  binary.LittleEndian.Uint32(row[11:]),
		rightSplit: binary.LittleEndian.Uint32(row[15:]),
		amount:     [6]byte(row[23:29]),
		date:       binary.LittleEndian.Uint32(row[29:]),
		kind:       row[37],
		direction:  row[38],
	}
}

func (p *mauiJournalProbe) finish(ctx context.Context, accounts []MAUIAccount, open *mauiOpenProbe) (*MAUIJournalPreview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p.joinSplitFragments()
	splits, applications := &p.preview.Splits, &p.preview.Applications
	if splits.CandidateRecords+splits.OpaqueRecords+applications.CandidateRecords+applications.OpaqueRecords == 0 && p.docDecoded == 0 {
		return nil, nil
	}
	byID := make(map[uint32]MAUIAccount, len(accounts))
	for _, account := range accounts {
		byID[account.ID] = account
	}
	validGroups := make(map[uint32]bool, len(p.groups))
	sampled := make(map[string]int)
	documents := p.documentIndex()
	matched := make(map[uint32]bool)
	unknownKinds := 0
	for _, id := range slices.Sorted(maps.Keys(p.groups)) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		group := p.groups[id]
		if group.invalid || id == ^uint32(0) {
			continue
		}
		preview, ok := p.walkGroup(ctx, id, group.count, byID, sampled)
		if !ok {
			continue
		}
		p.decorateDocument(&preview, p.splits[id+1], documents, matched, &unknownKinds)
		validGroups[id] = true
		if p.inventory != nil {
			p.inventory.observeGroup(id, preview.Classification)
		}
		if p.trial != nil {
			p.trial.observeGroup(id, preview.Classification)
		}
		if open != nil && !applications.Limited {
			open.observeGroup(p.splits, id, preview.Classification)
		}
		splits.DecodedGroups++
		splits.DecodedSplits += group.count
		switch preview.Classification {
		case "nonposting":
			splits.NonpostingGroups++
		case "posting_candidate":
			splits.PostingGroups++
		case "unresolved":
			splits.UnresolvedGroups++
		}
		if sampled[preview.Classification] < mauiJournalGroupSamples {
			sampled[preview.Classification]++
			splits.Groups = append(splits.Groups, preview)
		}
	}
	if !splits.Limited {
		splits.InvalidRecords = splits.CandidateRecords - splits.DecodedSplits
	}

	if err := p.finishApplications(ctx, validGroups, accounts, open); err != nil {
		return nil, err
	}
	p.finishDocuments(documents, matched, unknownKinds)
	return &p.preview, ctx.Err()
}

type mauiDocumentIndex struct {
	byGroup map[uint32][]mauiDocumentHeader
	numbers map[uint32]int
}

func (p *mauiJournalProbe) documentIndex() mauiDocumentIndex {
	index := mauiDocumentIndex{
		byGroup: make(map[uint32][]mauiDocumentHeader, len(p.docHeaders)),
		numbers: make(map[uint32]int, len(p.docHeaders)),
	}
	if p.docLimited {
		return index
	}
	for _, header := range p.docHeaders {
		index.byGroup[header.GroupID] = append(index.byGroup[header.GroupID], header)
		index.numbers[header.JournalNumber]++
	}
	return index
}

func (p *mauiJournalProbe) decorateDocument(group *MAUIJournalGroup, head mauiSplit, index mauiDocumentIndex, matched map[uint32]bool, unknownKinds *int) {
	if !p.docLimited {
		headers := index.byGroup[group.ID]
		if len(headers) == 1 && index.numbers[headers[0].JournalNumber] == 1 && headers[0].Date == head.date {
			group.JournalNumber = headers[0].journalKey()
			matched[group.ID] = true
		}
	}
	if len(head.kindSuffix) == 0 {
		return
	}
	kind, ok := decodeMAUIDocumentKind(head.kindSuffix)
	if !ok {
		return
	}
	label := kind.journalType()
	if label == "" {
		*unknownKinds++
		return
	}
	group.DocumentType = label
	if !head.hasFlags {
		return
	}
	settled, known := kind.settlement(head.flags)
	if !known {
		return
	}
	if settled {
		group.Settlement = "settled"
	} else {
		group.Settlement = "open"
	}
}

func (p *mauiJournalProbe) finishDocuments(index mauiDocumentIndex, matched map[uint32]bool, unknownKinds int) {
	if p.docDecoded == 0 && unknownKinds == 0 && !p.docLimited {
		return
	}
	rejected := 0
	if !p.docLimited {
		for id, headers := range index.byGroup {
			if !matched[id] {
				rejected += len(headers)
			}
		}
	}
	p.preview.Documents = &MAUIDocumentCoverage{
		DecodedHeaders: p.docDecoded,
		Matched:        len(matched),
		Rejected:       rejected,
		UnknownKinds:   unknownKinds,
		Limited:        p.docLimited,
	}
}

func (p *mauiJournalProbe) walkGroup(ctx context.Context, id uint32, count int, accounts map[uint32]MAUIAccount, sampled map[string]int) (MAUIJournalGroup, bool) {
	preview := MAUIJournalGroup{ID: id, SplitCount: count}
	date := p.splits[id+1].date
	next := id + 1
	nonposting, unknown, hasPostingAmount := false, false, false
	var net int64
	// The record count bounds the walk even with cycles. In a singly linked
	// chain, revisiting a split prevents termination, so no visited set is needed.
	var sample [mauiJournalSplitSamples]MAUIJournalSplit
	for index := range count {
		if index%256 == 0 && ctx.Err() != nil {
			return MAUIJournalGroup{}, false
		}
		split, present := p.splits[next]
		if !present || split.group != id || split.date != date {
			return MAUIJournalGroup{}, false
		}
		next = split.next
		if split.AccountID != 0 {
			if account, found := accounts[uint32(split.AccountID)]; found {
				split.AccountName, split.AccountNativeType = account.Name, account.NativeType()
			}
			nonposting = nonposting || split.AccountNativeType == "NONPOSTING"
			unknown = unknown || split.AccountNativeType == ""
			if split.Cents != nil {
				hasPostingAmount = hasPostingAmount || *split.Cents != 0
				net += *split.Cents
			}
		}
		if index < len(sample) {
			sample[index] = split.MAUIJournalSplit
		}
	}
	if next != 0 {
		return MAUIJournalGroup{}, false
	}
	preview.Classification = "unresolved"
	if nonposting {
		preview.Classification = "nonposting"
	} else if hasPostingAmount && !unknown && net == 0 {
		preview.Classification = "posting_candidate"
	}
	if sampled[preview.Classification] < mauiJournalGroupSamples {
		day, _ := mauiDate(date)
		preview.Date = day.Format(time.DateOnly)
		preview.Splits = slices.Clone(sample[:min(count, len(sample))])
	}
	return preview, true
}

func (p *mauiJournalProbe) finishApplications(ctx context.Context, validGroups map[uint32]bool, accounts []MAUIAccount, open *mauiOpenProbe) error {
	if p.preview.Splits.Limited || p.preview.Applications.Limited {
		return nil
	}
	report := &p.preview.Applications
	sampled := make(map[byte]int)
	var supplemental *mauiSupplementalContext
	for _, id := range slices.Sorted(maps.Keys(p.links)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		link := p.links[id]
		partner := p.links[link.reciprocal]
		if !link.isReciprocal(id, partner) ||
			!validGroups[link.leftGroup] || !validGroups[link.rightGroup] ||
			p.splits[link.leftSplit].group != link.leftGroup || p.splits[link.rightSplit].group != link.rightGroup {
			if open != nil {
				open.flagLink(link)
			}
			continue
		}
		if link.direction != 0 {
			continue
		}
		kind := ""
		switch link.kind {
		case 4:
			kind = "receivable_payment"
		case 6:
			kind = "payable_payment"
		case 8:
			kind = "vendor_credit"
		default:
			report.ReciprocalPairs++
			if supplemental == nil {
				supplemental = newMAUISupplementalContext(p.splits, p.links, validGroups, accounts, p.inventory)
			}
			if _, resolved := supplemental.resolveMAUISupplementalLink(id, link, partner); resolved {
				report.SupplementalPairs++
				continue
			}
			report.UnclassifiedPairs++
			if open != nil {
				open.flagLink(link)
			}
			continue
		}
		date, validDate := mauiDate(link.date)
		cents, validAmount := mauiCents(link.amount[:])
		if !validDate || !validAmount || link.leftGroup == link.rightGroup {
			if open != nil {
				open.flagLink(link)
			}
			continue
		}
		if open != nil {
			open.observeApplication(link, cents)
		}
		report.ReciprocalPairs++
		switch link.kind {
		case 4:
			report.ReceivablePayments++
		case 6:
			report.PayablePayments++
		case 8:
			report.VendorCredits++
		}
		if sampled[link.kind] < mauiApplicationSamples {
			sampled[link.kind]++
			report.Samples = append(report.Samples, MAUIApplication{
				ID: id, ReciprocalID: link.reciprocal, Kind: kind, DocumentGroup: link.leftGroup,
				DocumentSplit: link.leftSplit, RelatedGroup: link.rightGroup, RelatedSplit: link.rightSplit,
				Cents: cents, Date: date.Format(time.DateOnly),
			})
		}
	}
	report.InvalidRecords = report.CandidateRecords - 2*report.ReciprocalPairs
	return nil
}

func (l mauiLink) isReciprocal(id uint32, partner mauiLink) bool {
	return l.reciprocal != 0 && l.reciprocal != id && partner.reciprocal == id &&
		l.direction <= 1 && partner.direction == 1-l.direction && l.kind == partner.kind &&
		l.leftGroup == partner.rightGroup && l.rightGroup == partner.leftGroup &&
		l.leftSplit == partner.rightSplit && l.rightSplit == partner.leftSplit &&
		l.date == partner.date && l.amount == partner.amount
}
