package backup

// Supplemental tag 0x07 classes are relationships with reciprocal pairs and
// endpoint context. They are not open-balance applications. Kinds 4, 6, and 8
// stay in the journal preview. This file does not change that preview.
//
// Scanner hook: thread the chart accounts into finishApplications. After
// validGroups is known and before the link loop, build the index once:
//
//	supplemental := newMAUISupplementalContext(p.splits, p.links, validGroups, accounts, p.inventory)
//
// In the default arm of the kind switch, after the direction-zero pair has
// passed the same reciprocal and chain checks as kinds 4, 6, and 8:
//
//	report.ReciprocalPairs++
//	if _, resolved := supplemental.resolveMAUISupplementalLink(id, link, partner); resolved {
//		continue
//	}
//	report.UnclassifiedPairs++
//	if open != nil {
//		open.flagLink(link)
//	}
//	continue
//
// A resolved pair is not an application. Do not call observeApplication and
// do not add its quantity or its repeated cents to a document balance. Leave
// MAUIOpenBalances.Provisional unchanged. On failure, keep the current
// unclassified handling. A 15-byte tag 0x07 frame is never an application
// record; mauiLinkClassifiableLength accepts only the 45-byte layout.
//
// Classes:
//   - undeposited_funds (kind 137): a deposit moves the signed amount through
//     the same Undeposited Funds account to a payment or sales receipt.
//   - item_quantity (kind 143): the amount field is a positive whole-unit
//     quantity equal to the target split's quantity, not money. The source
//     document kind is 0x11, which has no verified journal label. The target
//     is a bill or an item receipt. The two open payable rows touched by
//     unclassified links are this class, so their money balances are unchanged.
//   - intra_group_offset (kind 17): one invoice posts the signed amount on
//     one non-control account and the opposite amount on another.
//   - vendor_credit_companion (kind 72): the same signed amount as a validated
//     kind 8 vendor credit, on the other two splits of the same two groups.
//     Kind 8 remains the only open-balance application.
//
// Every class fails closed. Missing document kind, role, party, quantity, or
// the kind 8 partner leaves the pair unclassified.

type mauiLinkClass string

const (
	mauiLinkUndepositedFunds      mauiLinkClass = "undeposited_funds"
	mauiLinkItemQuantity          mauiLinkClass = "item_quantity"
	mauiLinkIntraGroupOffset      mauiLinkClass = "intra_group_offset"
	mauiLinkVendorCreditCompanion mauiLinkClass = "vendor_credit_companion"
)

type mauiLinkRole uint8

const (
	mauiLinkRoleUnspecified mauiLinkRole = iota
	mauiLinkRoleOther
	mauiLinkRoleReceivable
	mauiLinkRolePayable
	mauiLinkRoleUndeposited
)

// mauiLinkEndpoint is evidence from the split a direction-zero link names.
// DocumentKind is the group's head kind. Quantity is a verified whole-unit
// field when HasQuantity is set. Cents is the split's posting amount.
type mauiLinkEndpoint struct {
	GroupID         uint32
	SplitID         uint32
	AccountID       uint16
	Role            mauiLinkRole
	PartyID         uint16
	Cents           *int64
	Quantity        [6]byte
	HasQuantity     bool
	ItemID          uint16
	DocumentKind    mauiDocumentKind
	HasDocumentKind bool
}

// mauiSupplementalLink is not an open-balance delta. Quantity is set for an
// item-quantity link. Cents is set for a money class and must not be added to
// a document balance; a vendor-credit companion repeats the kind 8 amount.
type mauiSupplementalLink struct {
	Class    mauiLinkClass
	Quantity int64
	Cents    int64
}

// mauiLinkClassifiableLength reports whether a tag 0x07 frame has the
// reciprocal application layout. Shorter frames are opaque.
func mauiLinkClassifiableLength(rowLength int) bool {
	return rowLength == 45
}

// classifyMAUISupplementalLink classifies one validated direction-zero pair.
// creditID, credit, and creditPartner are the direction-zero kind 8
// application and its reciprocal. They are read only for kind 72.
func classifyMAUISupplementalLink(id uint32, link, partner mauiLink, left, right mauiLinkEndpoint, creditID uint32, credit, creditPartner mauiLink) (mauiSupplementalLink, bool) {
	if !link.isReciprocal(id, partner) || link.direction != 0 || link.leftGroup == 0 || link.rightGroup == 0 {
		return mauiSupplementalLink{}, false
	}
	if _, ok := mauiDate(link.date); !ok {
		return mauiSupplementalLink{}, false
	}
	if !supplementalEndpoint(link.leftGroup, link.leftSplit, left) || !supplementalEndpoint(link.rightGroup, link.rightSplit, right) {
		return mauiSupplementalLink{}, false
	}
	switch link.kind {
	case 137:
		return classifyUndepositedFundsLink(link, left, right)
	case 143:
		return classifyItemQuantityLink(link, left, right)
	case 17:
		return classifyIntraGroupOffset(link, left, right)
	case 72:
		return classifyVendorCreditCompanion(link, left, right, creditID, credit, creditPartner)
	default:
		return mauiSupplementalLink{}, false
	}
}

func supplementalEndpoint(group, split uint32, endpoint mauiLinkEndpoint) bool {
	return split != 0 && endpoint.GroupID == group && endpoint.SplitID == split
}

func classifyUndepositedFundsLink(link mauiLink, left, right mauiLinkEndpoint) (mauiSupplementalLink, bool) {
	cents, ok := mauiCents(link.amount[:])
	if !ok || left.Cents == nil || right.Cents == nil || cents != *left.Cents || cents != -*right.Cents {
		return mauiSupplementalLink{}, false
	}
	if left.GroupID == right.GroupID || left.AccountID == 0 || left.AccountID != right.AccountID {
		return mauiSupplementalLink{}, false
	}
	if left.Role != mauiLinkRoleUndeposited || right.Role != mauiLinkRoleUndeposited {
		return mauiSupplementalLink{}, false
	}
	if left.PartyID == 0 || left.PartyID != right.PartyID {
		return mauiSupplementalLink{}, false
	}
	if !left.HasDocumentKind || !right.HasDocumentKind || left.DocumentKind != mauiDocumentDeposit {
		return mauiSupplementalLink{}, false
	}
	if right.DocumentKind != mauiDocumentPayment && right.DocumentKind != mauiDocumentSalesReceipt {
		return mauiSupplementalLink{}, false
	}
	return mauiSupplementalLink{Class: mauiLinkUndepositedFunds, Cents: cents}, true
}

func classifyItemQuantityLink(link mauiLink, left, right mauiLinkEndpoint) (mauiSupplementalLink, bool) {
	if _, isMoney := mauiCents(link.amount[:]); isMoney {
		return mauiSupplementalLink{}, false
	}
	quantity, ok := mauiWholeInventoryQuantity(link.amount)
	if !ok || quantity <= 0 {
		return mauiSupplementalLink{}, false
	}
	if !right.HasQuantity || right.Quantity != link.amount || !left.HasQuantity {
		return mauiSupplementalLink{}, false
	}
	if _, ok := mauiWholeInventoryQuantity(left.Quantity); !ok {
		return mauiSupplementalLink{}, false
	}
	if left.ItemID == 0 || left.ItemID != right.ItemID || left.PartyID != right.PartyID {
		return mauiSupplementalLink{}, false
	}
	if left.GroupID == right.GroupID || left.AccountID == 0 || left.AccountID != right.AccountID {
		return mauiSupplementalLink{}, false
	}
	if left.Role != mauiLinkRoleOther || right.Role != mauiLinkRoleOther {
		return mauiSupplementalLink{}, false
	}
	// Kind 0x11 is the observed source document. The journal workbook does not
	// give it a label, so the helper keeps the code and does not name it.
	if !left.HasDocumentKind || !right.HasDocumentKind || left.DocumentKind != 0x11 {
		return mauiSupplementalLink{}, false
	}
	if right.DocumentKind != mauiDocumentBill && right.DocumentKind != mauiDocumentItemReceipt {
		return mauiSupplementalLink{}, false
	}
	return mauiSupplementalLink{Class: mauiLinkItemQuantity, Quantity: quantity}, true
}

func classifyIntraGroupOffset(link mauiLink, left, right mauiLinkEndpoint) (mauiSupplementalLink, bool) {
	cents, ok := mauiCents(link.amount[:])
	if !ok || cents == 0 || left.Cents == nil || right.Cents == nil || cents != *left.Cents || cents != -*right.Cents {
		return mauiSupplementalLink{}, false
	}
	if left.GroupID != right.GroupID || left.SplitID == right.SplitID {
		return mauiSupplementalLink{}, false
	}
	if left.AccountID == 0 || left.AccountID == right.AccountID || left.PartyID != right.PartyID {
		return mauiSupplementalLink{}, false
	}
	if left.Role != mauiLinkRoleOther || right.Role != mauiLinkRoleOther {
		return mauiSupplementalLink{}, false
	}
	if !left.HasDocumentKind || !right.HasDocumentKind ||
		left.DocumentKind != mauiDocumentInvoice || right.DocumentKind != mauiDocumentInvoice {
		return mauiSupplementalLink{}, false
	}
	return mauiSupplementalLink{Class: mauiLinkIntraGroupOffset, Cents: cents}, true
}

func classifyVendorCreditCompanion(link mauiLink, left, right mauiLinkEndpoint, creditID uint32, credit, creditPartner mauiLink) (mauiSupplementalLink, bool) {
	cents, ok := mauiCents(link.amount[:])
	if !ok || !credit.isReciprocal(creditID, creditPartner) || credit.direction != 0 || credit.kind != 8 {
		return mauiSupplementalLink{}, false
	}
	if creditID == 0 || link.amount != credit.amount || link.date != credit.date {
		return mauiSupplementalLink{}, false
	}
	if link.leftGroup != credit.rightGroup || link.rightGroup != credit.leftGroup || link.leftGroup == link.rightGroup {
		return mauiSupplementalLink{}, false
	}
	if credit.leftSplit == 0 || credit.rightSplit == 0 ||
		link.leftSplit == credit.leftSplit || link.leftSplit == credit.rightSplit ||
		link.rightSplit == credit.leftSplit || link.rightSplit == credit.rightSplit {
		return mauiSupplementalLink{}, false
	}
	if !left.HasDocumentKind || !right.HasDocumentKind ||
		left.DocumentKind != mauiDocumentVendorCredit || right.DocumentKind != mauiDocumentBill {
		return mauiSupplementalLink{}, false
	}
	// The one verified pair posts the applied amount on the credit's expense
	// split and names the bill's payable split. The payable amount can be larger.
	if left.Role != mauiLinkRoleOther || right.Role != mauiLinkRolePayable ||
		left.Cents == nil || right.Cents == nil || *left.Cents != cents {
		return mauiSupplementalLink{}, false
	}
	return mauiSupplementalLink{Class: mauiLinkVendorCreditCompanion, Cents: cents}, true
}

const mauiUndepositedFundsName = "Undeposited Funds"

// mauiSupplementalContext matches direction-zero links to validated chains.
// Building it is one pass over the chains, the chart, and the link map.
// Each later lookup is constant time. Kind 8 credits are indexed from pairs
// that already pass the journal's vendor-credit checks, so a kind 72
// companion does not scan the link map again.
type mauiSupplementalContext struct {
	splits    map[uint32]mauiSplit
	valid     map[uint32]bool
	roles     map[uint16]mauiLinkRole
	kinds     map[uint32]mauiGroupDocument
	inventory *mauiInventoryProbe
	credits   map[mauiVendorCreditKey]mauiVendorCredit
	ambiguous map[mauiVendorCreditKey]bool
	built     map[uint32]mauiLinkEndpoint
	absent    map[uint32]bool
}

type mauiGroupDocument struct {
	kind mauiDocumentKind
	ok   bool
}

type mauiVendorCreditKey struct {
	leftGroup, rightGroup uint32
	amount                [6]byte
	date                  uint32
}

type mauiVendorCredit struct {
	id            uint32
	link, partner mauiLink
}

// newMAUISupplementalContext indexes native account roles, verified document
// kinds, companion quantities, and kind 8 vendor credits. inventory may be
// nil; quantity classes then fail closed. The returned context does not
// retain the link map.
func newMAUISupplementalContext(splits map[uint32]mauiSplit, links map[uint32]mauiLink, validGroups map[uint32]bool, accounts []MAUIAccount, inventory *mauiInventoryProbe) *mauiSupplementalContext {
	context := &mauiSupplementalContext{
		splits:    splits,
		valid:     validGroups,
		roles:     mauiLinkAccountRoles(accounts),
		kinds:     make(map[uint32]mauiGroupDocument, len(validGroups)),
		inventory: inventory,
		credits:   make(map[mauiVendorCreditKey]mauiVendorCredit),
		ambiguous: make(map[mauiVendorCreditKey]bool),
		built:     make(map[uint32]mauiLinkEndpoint),
		absent:    make(map[uint32]bool),
	}
	if context.valid == nil {
		context.valid = map[uint32]bool{}
	}
	for group := range context.valid {
		head := splits[group+1]
		document := mauiGroupDocument{}
		if head.ID == group+1 && head.group == group {
			document.kind, document.ok = decodeMAUIDocumentKind(head.kindSuffix)
		}
		context.kinds[group] = document
	}
	for id, link := range links {
		if link.kind != 8 || link.direction != 0 {
			continue
		}
		partner := links[link.reciprocal]
		if !validatedVendorCredit(id, link, partner, context.valid, splits) {
			continue
		}
		key := mauiVendorCreditKey{leftGroup: link.leftGroup, rightGroup: link.rightGroup, amount: link.amount, date: link.date}
		if context.ambiguous[key] {
			continue
		}
		if previous, exists := context.credits[key]; exists && previous.id != id {
			delete(context.credits, key)
			context.ambiguous[key] = true
			continue
		}
		context.credits[key] = mauiVendorCredit{id: id, link: link, partner: partner}
	}
	return context
}

// resolveMAUISupplementalLink classifies one direction-zero pair from native
// chain, account, document, and quantity evidence. A true result resolves
// that pair's finding flag. Cents and Quantity describe the link; they are
// not open-balance deltas.
func (c *mauiSupplementalContext) resolveMAUISupplementalLink(id uint32, link, partner mauiLink) (mauiSupplementalLink, bool) {
	if c == nil {
		return mauiSupplementalLink{}, false
	}
	left, ok := c.endpoint(link.leftGroup, link.leftSplit)
	if !ok {
		return mauiSupplementalLink{}, false
	}
	right, ok := c.endpoint(link.rightGroup, link.rightSplit)
	if !ok {
		return mauiSupplementalLink{}, false
	}
	var creditID uint32
	var credit, creditPartner mauiLink
	if link.kind == 72 {
		hit, found := c.vendorCredit(link)
		if !found {
			return mauiSupplementalLink{}, false
		}
		creditID, credit, creditPartner = hit.id, hit.link, hit.partner
	}
	return classifyMAUISupplementalLink(id, link, partner, left, right, creditID, credit, creditPartner)
}

func (c *mauiSupplementalContext) vendorCredit(link mauiLink) (mauiVendorCredit, bool) {
	key := mauiVendorCreditKey{leftGroup: link.rightGroup, rightGroup: link.leftGroup, amount: link.amount, date: link.date}
	if c.ambiguous[key] {
		return mauiVendorCredit{}, false
	}
	hit, ok := c.credits[key]
	return hit, ok
}

func (c *mauiSupplementalContext) endpoint(group, splitID uint32) (mauiLinkEndpoint, bool) {
	if splitID == 0 || !c.valid[group] {
		return mauiLinkEndpoint{}, false
	}
	if endpoint, ok := c.built[splitID]; ok {
		if endpoint.GroupID != group || endpoint.SplitID != splitID {
			return mauiLinkEndpoint{}, false
		}
		return endpoint, true
	}
	if c.absent[splitID] {
		return mauiLinkEndpoint{}, false
	}
	split, ok := c.splits[splitID]
	if !ok {
		c.absent[splitID] = true
		return mauiLinkEndpoint{}, false
	}
	if split.ID != splitID || split.group != group {
		return mauiLinkEndpoint{}, false
	}
	document := c.kinds[group]
	endpoint := mauiLinkEndpoint{
		GroupID: group, SplitID: splitID, AccountID: split.AccountID,
		Role: c.roles[split.AccountID], PartyID: split.party, Cents: split.Cents,
		DocumentKind: document.kind, HasDocumentKind: document.ok,
	}
	if quantity, item, ok := mauiSupplementalQuantity(c.inventory, split); ok {
		endpoint.Quantity = quantity
		endpoint.HasQuantity = true
		endpoint.ItemID = item
	}
	c.built[splitID] = endpoint
	return endpoint, true
}

func validatedVendorCredit(id uint32, link, partner mauiLink, validGroups map[uint32]bool, splits map[uint32]mauiSplit) bool {
	if !link.isReciprocal(id, partner) || link.direction != 0 || link.kind != 8 || link.leftGroup == link.rightGroup {
		return false
	}
	if !validGroups[link.leftGroup] || !validGroups[link.rightGroup] {
		return false
	}
	if splits[link.leftSplit].group != link.leftGroup || splits[link.rightSplit].group != link.rightGroup {
		return false
	}
	if _, ok := mauiDate(link.date); !ok {
		return false
	}
	_, ok := mauiCents(link.amount[:])
	return ok
}

// mauiLinkAccountRoles maps a native chart type onto link evidence. Exactly
// one Other Current Asset account named Undeposited Funds is the undeposited
// role. Zero or several such accounts leave those IDs unresolved.
func mauiLinkAccountRoles(accounts []MAUIAccount) map[uint16]mauiLinkRole {
	byID := make(map[uint16]MAUIAccount, len(accounts))
	for _, account := range accounts {
		if account.ID == 0 || account.ID > 0xffff {
			continue
		}
		byID[uint16(account.ID)] = account
	}
	roles := make(map[uint16]mauiLinkRole, len(byID))
	var undeposited []uint16
	for id, account := range byID {
		switch account.NativeType() {
		case "AR":
			roles[id] = mauiLinkRoleReceivable
		case "AP":
			roles[id] = mauiLinkRolePayable
		case "":
			roles[id] = mauiLinkRoleUnspecified
		default:
			roles[id] = mauiLinkRoleOther
			if account.NativeType() == "OCASSET" && account.Name == mauiUndepositedFundsName {
				undeposited = append(undeposited, id)
			}
		}
	}
	switch len(undeposited) {
	case 1:
		roles[undeposited[0]] = mauiLinkRoleUndeposited
	default:
		for _, id := range undeposited {
			roles[id] = mauiLinkRoleUnspecified
		}
	}
	return roles
}

// mauiSupplementalQuantity reads a verified tag 0x0d companion. Inventory and
// noninventory items use that same body. A missing, conflicting, or
// account-mismatched companion is not evidence, and quantities outside the
// whole-unit encoding are rejected rather than scaled or inferred.
func mauiSupplementalQuantity(inventory *mauiInventoryProbe, split mauiSplit) ([6]byte, uint16, bool) {
	var quantity [6]byte
	if inventory == nil {
		return quantity, 0, false
	}
	record, found := inventory.companions[split.ID]
	if !found || !record.valid || record.conflict || record.split.ID != split.ID {
		return quantity, 0, false
	}
	if record.split.ItemID == 0 || record.itemID != uint32(record.split.ItemID) {
		return quantity, 0, false
	}
	if record.split.AccountID == 0 || record.split.AccountID != split.AccountID {
		return quantity, 0, false
	}
	item, known := inventory.items[record.itemID]
	if !known || item.conflict {
		return quantity, 0, false
	}
	if _, ok := mauiWholeInventoryQuantity(record.split.Quantity); !ok {
		return quantity, 0, false
	}
	return record.split.Quantity, record.split.ItemID, true
}
