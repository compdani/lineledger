package backup

import (
	"encoding/binary"
	"testing"
)

func TestClassifyMAUIUndepositedFundsLink(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	amount := journalTestAmount(-10_000)
	for _, target := range []mauiDocumentKind{mauiDocumentPayment, mauiDocumentSalesReceipt} {
		link, partner := supplementalPair(10, 9, 100, 101, 200, 201, amount, date, 137)
		left := newLinkEndpoint(100, 101, 7, mauiLinkRoleUndeposited, 12, -10_000, target)
		left.DocumentKind = mauiDocumentDeposit
		right := newLinkEndpoint(200, 201, 7, mauiLinkRoleUndeposited, 12, 10_000, target)
		got, ok := classifyMAUISupplementalLink(10, link, partner, left, right, 0, mauiLink{}, mauiLink{})
		if !ok || got.Class != mauiLinkUndepositedFunds || got.Cents != -10_000 || got.Quantity != 0 {
			t.Fatalf("target %d: got %+v ok %v", target, got, ok)
		}
	}
}

func TestClassifyMAUIItemQuantityLink(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	ordered := [6]byte{1, 0, 0, 28, 0, 0}
	received := [6]byte{1, 0, 0, 15, 0, 0}
	for _, target := range []mauiDocumentKind{mauiDocumentBill, mauiDocumentItemReceipt} {
		link, partner := supplementalPair(20, 19, 300, 301, 400, 401, received[:], date, 143)
		left := newLinkEndpoint(300, 301, 6, mauiLinkRoleOther, 0, 4_130, target)
		left.DocumentKind = 0x11
		left.HasQuantity, left.Quantity, left.ItemID = true, ordered, 6
		right := newLinkEndpoint(400, 401, 6, mauiLinkRoleOther, 0, 2_212, target)
		right.HasQuantity, right.Quantity, right.ItemID = true, received, 6
		got, ok := classifyMAUISupplementalLink(20, link, partner, left, right, 0, mauiLink{}, mauiLink{})
		if !ok || got.Class != mauiLinkItemQuantity || got.Quantity != 15 || got.Cents != 0 {
			t.Fatalf("target %d: got %+v ok %v", target, got, ok)
		}
	}
}

func TestClassifyMAUIIntraGroupOffset(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	link, partner := supplementalPair(30, 29, 500, 501, 500, 502, journalTestAmount(-22_000), date, 17)
	left := newLinkEndpoint(500, 501, 21, mauiLinkRoleOther, 0, -22_000, mauiDocumentInvoice)
	right := newLinkEndpoint(500, 502, 89, mauiLinkRoleOther, 0, 22_000, mauiDocumentInvoice)
	got, ok := classifyMAUISupplementalLink(30, link, partner, left, right, 0, mauiLink{}, mauiLink{})
	if !ok || got.Class != mauiLinkIntraGroupOffset || got.Cents != -22_000 {
		t.Fatalf("got %+v ok %v", got, ok)
	}
}

func TestClassifyMAUIVendorCreditCompanion(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	amount := journalTestAmount(-2_500)
	credit, creditPartner := supplementalPair(40, 39, 600, 601, 700, 701, amount, date, 8)
	link, partner := supplementalPair(42, 41, 700, 702, 600, 603, amount, date, 72)
	left := newLinkEndpoint(700, 702, 60, mauiLinkRoleOther, 0, -2_500, mauiDocumentVendorCredit)
	right := newLinkEndpoint(600, 603, 11, mauiLinkRolePayable, 34, -4_500, mauiDocumentBill)
	got, ok := classifyMAUISupplementalLink(42, link, partner, left, right, 40, credit, creditPartner)
	if !ok || got.Class != mauiLinkVendorCreditCompanion || got.Cents != -2_500 || got.Quantity != 0 {
		t.Fatalf("got %+v ok %v", got, ok)
	}
	if _, ok := classifyMAUISupplementalLink(42, link, partner, left, right, 0, mauiLink{}, mauiLink{}); ok {
		t.Fatal("kind 72 classified without its vendor credit")
	}
}

func TestClassifyMAUISupplementalLinkRejectsIncompleteEvidence(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	received := [6]byte{1, 0, 0, 15, 0, 0}
	quantityLink, quantityPartner := supplementalPair(20, 19, 300, 301, 400, 401, received[:], date, 143)
	quantityLeft := newLinkEndpoint(300, 301, 6, mauiLinkRoleOther, 0, 100, 0x11)
	quantityLeft.HasQuantity, quantityLeft.Quantity, quantityLeft.ItemID = true, received, 6
	quantityRight := newLinkEndpoint(400, 401, 6, mauiLinkRoleOther, 0, 100, mauiDocumentBill)
	quantityRight.HasQuantity, quantityRight.Quantity, quantityRight.ItemID = true, received, 6

	funds, fundsPartner := supplementalPair(10, 9, 100, 101, 200, 201, journalTestAmount(-500), date, 137)
	fundsLeft := newLinkEndpoint(100, 101, 7, mauiLinkRoleUndeposited, 12, -500, mauiDocumentDeposit)
	fundsRight := newLinkEndpoint(200, 201, 7, mauiLinkRoleUndeposited, 12, 500, mauiDocumentPayment)

	offset, offsetPartner := supplementalPair(30, 29, 500, 501, 500, 502, journalTestAmount(-80), date, 17)
	offsetLeft := newLinkEndpoint(500, 501, 21, mauiLinkRoleOther, 0, -80, mauiDocumentInvoice)
	offsetRight := newLinkEndpoint(500, 502, 89, mauiLinkRoleOther, 0, 80, mauiDocumentInvoice)

	credit, creditPartner := supplementalPair(40, 39, 600, 601, 700, 701, journalTestAmount(-25), date, 8)
	companion, companionPartner := supplementalPair(42, 41, 700, 702, 600, 603, journalTestAmount(-25), date, 72)
	companionLeft := newLinkEndpoint(700, 702, 60, mauiLinkRoleOther, 0, -25, mauiDocumentVendorCredit)
	companionRight := newLinkEndpoint(600, 603, 11, mauiLinkRolePayable, 4, -40, mauiDocumentBill)

	payment, paymentPartner := supplementalPair(2, 1, 100, 103, 200, 201, journalTestAmount(-56), date, 4)
	paymentLeft := newLinkEndpoint(100, 103, 31, mauiLinkRoleOther, 8, -56, mauiDocumentInvoice)
	paymentRight := newLinkEndpoint(200, 201, 4, mauiLinkRoleReceivable, 8, 56, mauiDocumentPayment)
	moneyQuantity, moneyQuantityPartner := supplementalPair(21, 18, 300, 301, 400, 401, journalTestAmount(1_500), date, 143)
	cross, crossPartner := supplementalPair(31, 28, 500, 501, 800, 802, journalTestAmount(-80), date, 17)
	crossRight := newLinkEndpoint(800, 802, 89, mauiLinkRoleOther, 0, 80, mauiDocumentInvoice)
	brokenCredit := creditPartner
	brokenCredit.reciprocal = 99

	tests := []struct {
		name          string
		id            uint32
		link          mauiLink
		partner       mauiLink
		left          mauiLinkEndpoint
		right         mauiLinkEndpoint
		credit        mauiLink
		partnerCredit mauiLink
		creditID      uint32
	}{
		{name: "direction one", id: 19, link: quantityPartner, partner: quantityLink, left: quantityRight, right: quantityLeft},
		{name: "kind 4 stays in the preview", id: 2, link: payment, partner: paymentPartner, left: paymentLeft, right: paymentRight},
		{name: "quantity is money", id: 21, link: moneyQuantity, partner: moneyQuantityPartner, left: quantityLeft, right: quantityRight},
		{name: "quantity mismatch", id: 20, link: quantityLink, partner: quantityPartner, left: quantityLeft, right: changedQuantity(quantityRight)},
		{name: "quantity on a control account", id: 20, link: quantityLink, partner: quantityPartner, left: withRole(quantityLeft, mauiLinkRolePayable), right: quantityRight},
		{name: "missing source kind", id: 20, link: quantityLink, partner: quantityPartner, left: withoutKind(quantityLeft), right: quantityRight},
		{name: "undeposited amount mismatch", id: 10, link: funds, partner: fundsPartner, left: fundsLeft, right: withCents(fundsRight, 400)},
		{name: "undeposited party missing", id: 10, link: funds, partner: fundsPartner, left: withParty(fundsLeft, 0), right: fundsRight},
		{name: "undeposited target is a check", id: 10, link: funds, partner: fundsPartner, left: fundsLeft, right: withKind(fundsRight, mauiDocumentCheck)},
		{name: "offset across groups", id: 31, link: cross, partner: crossPartner, left: offsetLeft, right: crossRight},
		{name: "offset on a payable account", id: 30, link: offset, partner: offsetPartner, left: offsetLeft, right: withRole(offsetRight, mauiLinkRolePayable)},
		{name: "companion amount differs", id: 42, link: companion, partner: companionPartner, left: companionLeft, right: companionRight, credit: withAmount(credit, journalTestAmount(-10)), partnerCredit: withAmount(creditPartner, journalTestAmount(-10)), creditID: 40},
		{name: "companion credit is not reciprocal", id: 42, link: companion, partner: companionPartner, left: companionLeft, right: companionRight, credit: credit, partnerCredit: brokenCredit, creditID: 40},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, ok := classifyMAUISupplementalLink(test.id, test.link, test.partner, test.left, test.right, test.creditID, test.credit, test.partnerCredit); ok {
				t.Fatal("classified incomplete evidence")
			}
		})
	}
	if mauiLinkClassifiableLength(15) || !mauiLinkClassifiableLength(45) || mauiLinkClassifiableLength(46) {
		t.Fatal("unexpected classifiable frame length")
	}
}

func supplementalPair(id, partner, left, leftSplit, right, rightSplit uint32, amount []byte, date uint32, kind byte) (mauiLink, mauiLink) {
	var encoded [6]byte
	copy(encoded[:], amount)
	forward := mauiLink{
		reciprocal: partner, leftGroup: left, leftSplit: leftSplit,
		rightGroup: right, rightSplit: rightSplit, amount: encoded, date: date, kind: kind,
	}
	backward := mauiLink{
		reciprocal: id, leftGroup: right, leftSplit: rightSplit,
		rightGroup: left, rightSplit: leftSplit, amount: encoded, date: date, kind: kind, direction: 1,
	}
	return forward, backward
}

func newLinkEndpoint(group, split uint32, account uint16, role mauiLinkRole, party uint16, cents int64, kind mauiDocumentKind) mauiLinkEndpoint {
	value := cents
	return mauiLinkEndpoint{
		GroupID: group, SplitID: split, AccountID: account, Role: role, PartyID: party,
		Cents: &value, DocumentKind: kind, HasDocumentKind: true,
	}
}

func changedQuantity(endpoint mauiLinkEndpoint) mauiLinkEndpoint {
	endpoint.Quantity[3]++
	return endpoint
}

func withRole(endpoint mauiLinkEndpoint, role mauiLinkRole) mauiLinkEndpoint {
	endpoint.Role = role
	return endpoint
}

func withoutKind(endpoint mauiLinkEndpoint) mauiLinkEndpoint {
	endpoint.HasDocumentKind = false
	return endpoint
}

func withCents(endpoint mauiLinkEndpoint, cents int64) mauiLinkEndpoint {
	value := cents
	endpoint.Cents = &value
	return endpoint
}

func withParty(endpoint mauiLinkEndpoint, party uint16) mauiLinkEndpoint {
	endpoint.PartyID = party
	return endpoint
}

func withKind(endpoint mauiLinkEndpoint, kind mauiDocumentKind) mauiLinkEndpoint {
	endpoint.DocumentKind = kind
	return endpoint
}

func withGroup(endpoint mauiLinkEndpoint, group, split uint32) mauiLinkEndpoint {
	endpoint.GroupID, endpoint.SplitID = group, split
	return endpoint
}

func withAmount(link mauiLink, amount []byte) mauiLink {
	copy(link.amount[:], amount)
	return link
}

func TestResolveMAUISupplementalLinkFindingFlags(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	accounts := supplementalAccounts()
	received := [6]byte{1, 0, 0, 15, 0, 0}
	ordered := [6]byte{1, 0, 0, 28, 0, 0}

	splits := map[uint32]mauiSplit{}
	putLinkSplit(splits, 100, 101, 7, 12, -10_000, mauiDocumentDeposit)
	putLinkSplit(splits, 200, 201, 7, 12, 10_000, mauiDocumentPayment)
	putLinkSplit(splits, 210, 211, 7, 12, 4_000, mauiDocumentCheck)
	putLinkSplit(splits, 300, 301, 6, 0, 4_130, 0x11)
	putLinkSplit(splits, 400, 401, 6, 0, 2_212, mauiDocumentBill)
	putLinkSplit(splits, 310, 311, 6, 0, 900, 0x11)
	putLinkSplit(splits, 410, 411, 6, 0, -8_000, mauiDocumentBill)
	putLinkSplit(splits, 320, 321, 6, 0, 100, 0x11)
	putLinkSplit(splits, 420, 421, 11, 34, -3_000, mauiDocumentBill)
	putLinkSplit(splits, 500, 501, 21, 0, -22_000, mauiDocumentInvoice)
	putLinkSplit(splits, 500, 502, 89, 0, 22_000, mauiDocumentInvoice)
	putLinkSplit(splits, 600, 601, 11, 34, -4_500, mauiDocumentBill)
	putLinkSplit(splits, 600, 603, 11, 34, -4_500, mauiDocumentBill)
	putLinkSplit(splits, 700, 701, 60, 0, 2_500, mauiDocumentVendorCredit)
	putLinkSplit(splits, 700, 702, 60, 0, -2_500, mauiDocumentVendorCredit)
	putLinkSplit(splits, 800, 801, 31, 8, 1_000, mauiDocumentInvoice)
	putLinkSplit(splits, 900, 901, 31, 8, -1_000, mauiDocumentPayment)

	links := map[uint32]mauiLink{}
	storePair(links, 10, 9, 100, 101, 200, 201, journalTestAmount(-10_000), date, 137)
	storePair(links, 12, 11, 100, 101, 210, 211, journalTestAmount(-4_000), date, 137)
	storePair(links, 20, 19, 300, 301, 400, 401, received[:], date, 143)
	storePair(links, 22, 21, 310, 311, 410, 411, received[:], date, 143)
	storePair(links, 24, 23, 320, 321, 420, 421, received[:], date, 99)
	storePair(links, 30, 29, 500, 501, 500, 502, journalTestAmount(-22_000), date, 17)
	storePair(links, 40, 39, 600, 601, 700, 701, journalTestAmount(-2_500), date, 8)
	storePair(links, 42, 41, 700, 702, 600, 603, journalTestAmount(-2_500), date, 72)
	storePair(links, 2, 1, 800, 801, 900, 901, journalTestAmount(-500), date, 4)

	inventory := &mauiInventoryProbe{
		items: map[uint32]mauiInventoryListRecord{
			6: {inventory: true},
		},
		companions: map[uint32]mauiInventoryCompanionRecord{
			301: quantityCompanion(301, 6, 6, ordered),
			401: quantityCompanion(401, 6, 6, received),
			311: quantityCompanion(311, 6, 6, ordered),
			411: quantityCompanion(411, 6, 6, received),
			321: quantityCompanion(321, 6, 6, ordered),
			421: quantityCompanion(421, 6, 6, received),
		},
	}
	valid := map[uint32]bool{
		100: true, 200: true, 210: true, 300: true, 310: true, 320: true,
		400: true, 410: true, 420: true, 500: true, 600: true, 700: true, 800: true, 900: true,
	}
	context := newMAUISupplementalContext(splits, links, valid, accounts, inventory)

	resolved := map[uint32]mauiLinkClass{}
	var applied int64
	flagged := map[uint32]bool{}
	for _, id := range []uint32{10, 12, 20, 22, 24, 30, 40, 42, 2} {
		link := links[id]
		partner := links[link.reciprocal]
		class, ok := context.resolveMAUISupplementalLink(id, link, partner)
		if ok {
			resolved[id] = class.Class
			if class.Class == mauiLinkItemQuantity && class.Cents != 0 {
				t.Fatalf("quantity link %d carried cents %d", id, class.Cents)
			}
			continue
		}
		if link.kind == 4 || link.kind == 6 || link.kind == 8 {
			cents, _ := mauiCents(link.amount[:])
			applied += cents
			continue
		}
		flagged[link.leftGroup] = true
		flagged[link.rightGroup] = true
	}
	if applied != -3_000 {
		t.Fatalf("application total %d", applied)
	}
	want := map[uint32]mauiLinkClass{
		10: mauiLinkUndepositedFunds,
		20: mauiLinkItemQuantity,
		22: mauiLinkItemQuantity,
		30: mauiLinkIntraGroupOffset,
		42: mauiLinkVendorCreditCompanion,
	}
	if len(resolved) != len(want) {
		t.Fatalf("resolved %#v", resolved)
	}
	for id, class := range want {
		if resolved[id] != class {
			t.Fatalf("link %d class %s", id, resolved[id])
		}
	}
	for _, group := range []uint32{200, 400, 410, 500, 600, 700, 800, 900} {
		if flagged[group] {
			t.Fatalf("group %d stayed flagged", group)
		}
	}
	for _, group := range []uint32{100, 210, 320, 420} {
		if !flagged[group] {
			t.Fatalf("group %d lost an unresolved finding", group)
		}
	}

	_, ok := context.resolveMAUISupplementalLink(40, links[40], links[39])
	if ok {
		t.Fatal("kind 8 resolved as supplemental")
	}
	if _, ok := context.resolveMAUISupplementalLink(20, links[20], links[19]); !ok {
		t.Fatal("cached quantity endpoint did not resolve")
	}
	withoutCredit := newMAUISupplementalContext(splits, map[uint32]mauiLink{42: links[42], 41: links[41]}, valid, accounts, inventory)
	if _, ok := withoutCredit.resolveMAUISupplementalLink(42, links[42], links[41]); ok {
		t.Fatal("kind 72 resolved without a validated vendor credit")
	}
}

func TestResolveMAUISupplementalLinkRejectsAmbiguousEvidence(t *testing.T) {
	const date = 2024<<16 | 1<<8 | 9
	received := [6]byte{1, 0, 0, 15, 0, 0}
	splits := map[uint32]mauiSplit{}
	putLinkSplit(splits, 300, 301, 6, 0, 100, 0x11)
	putLinkSplit(splits, 400, 401, 6, 0, 100, mauiDocumentBill)
	putLinkSplit(splits, 100, 101, 7, 12, -500, mauiDocumentDeposit)
	putLinkSplit(splits, 200, 201, 7, 12, 500, mauiDocumentPayment)
	putLinkSplit(splits, 600, 601, 11, 4, -40, mauiDocumentBill)
	putLinkSplit(splits, 600, 603, 11, 4, -40, mauiDocumentBill)
	putLinkSplit(splits, 700, 701, 60, 0, 25, mauiDocumentVendorCredit)
	putLinkSplit(splits, 700, 702, 60, 0, -25, mauiDocumentVendorCredit)
	putLinkSplit(splits, 700, 704, 60, 0, 25, mauiDocumentVendorCredit)
	putLinkSplit(splits, 600, 605, 11, 4, -40, mauiDocumentBill)

	links := map[uint32]mauiLink{}
	storePair(links, 20, 19, 300, 301, 400, 401, received[:], date, 143)
	storePair(links, 10, 9, 100, 101, 200, 201, journalTestAmount(-500), date, 137)
	storePair(links, 40, 39, 600, 601, 700, 701, journalTestAmount(-25), date, 8)
	storePair(links, 44, 43, 600, 605, 700, 704, journalTestAmount(-25), date, 8)
	storePair(links, 42, 41, 700, 702, 600, 603, journalTestAmount(-25), date, 72)
	valid := map[uint32]bool{100: true, 200: true, 300: true, 400: true, 600: true, 700: true}

	conflict := &mauiInventoryProbe{
		items: map[uint32]mauiInventoryListRecord{6: {}},
		companions: map[uint32]mauiInventoryCompanionRecord{
			301: quantityCompanion(301, 6, 6, received),
			401: quantityCompanion(401, 6, 6, received),
		},
	}
	conflict.companions[401] = quantityCompanion(401, 6, 6, received)
	conflicted := conflict.companions[401]
	conflicted.conflict = true
	conflict.companions[401] = conflicted
	if _, ok := newMAUISupplementalContext(splits, links, valid, supplementalAccounts(), conflict).resolveMAUISupplementalLink(20, links[20], links[19]); ok {
		t.Fatal("conflicting companion resolved a quantity link")
	}

	fractional := quantityCompanion(401, 6, 6, [6]byte{1, 1, 0, 15, 0, 0})
	mismatch := &mauiInventoryProbe{
		items:      map[uint32]mauiInventoryListRecord{6: {inventory: false}},
		companions: map[uint32]mauiInventoryCompanionRecord{301: quantityCompanion(301, 6, 6, received), 401: fractional},
	}
	if _, ok := newMAUISupplementalContext(splits, links, valid, supplementalAccounts(), mismatch).resolveMAUISupplementalLink(20, links[20], links[19]); ok {
		t.Fatal("fractional noninventory quantity resolved")
	}
	clear := &mauiInventoryProbe{
		items: map[uint32]mauiInventoryListRecord{6: {inventory: false}},
		companions: map[uint32]mauiInventoryCompanionRecord{
			301: quantityCompanion(301, 6, 6, received),
			401: quantityCompanion(401, 6, 6, received),
		},
	}
	if class, ok := newMAUISupplementalContext(splits, links, valid, supplementalAccounts(), clear).resolveMAUISupplementalLink(20, links[20], links[19]); !ok || class.Class != mauiLinkItemQuantity || class.Quantity != 15 || class.Cents != 0 {
		t.Fatalf("noninventory companion: %+v %v", class, ok)
	}

	ambiguousAccounts := append(supplementalAccounts(), MAUIAccount{ID: 17, Name: mauiUndepositedFundsName, TypeCode: 2})
	if _, ok := newMAUISupplementalContext(splits, links, valid, ambiguousAccounts, nil).resolveMAUISupplementalLink(10, links[10], links[9]); ok {
		t.Fatal("ambiguous undeposited account resolved")
	}
	if _, ok := newMAUISupplementalContext(splits, links, valid, supplementalAccounts(), nil).resolveMAUISupplementalLink(42, links[42], links[41]); ok {
		t.Fatal("ambiguous vendor credit resolved")
	}
	if _, ok := (*mauiSupplementalContext)(nil).resolveMAUISupplementalLink(20, links[20], links[19]); ok {
		t.Fatal("nil context resolved")
	}
}

func supplementalAccounts() []MAUIAccount {
	return []MAUIAccount{
		{ID: 7, Name: mauiUndepositedFundsName, TypeCode: 2},
		{ID: 6, Name: "Materials", TypeCode: 12},
		{ID: 11, Name: "Accounts Payable", TypeCode: 5},
		{ID: 21, Name: "Freight", TypeCode: 12},
		{ID: 31, Name: "Accounts Receivable", TypeCode: 1},
		{ID: 60, Name: "Office Expense", TypeCode: 12},
		{ID: 89, Name: "Discounts", TypeCode: 12},
	}
}

func putLinkSplit(splits map[uint32]mauiSplit, group, id uint32, account, party uint16, cents int64, kind mauiDocumentKind) {
	value := cents
	split := mauiSplit{
		MAUIJournalSplit: MAUIJournalSplit{ID: id, AccountID: account, Cents: &value},
		group:            group,
		party:            party,
	}
	if id == group+1 {
		suffix := []byte{0x13, 0, 0, 0}
		binary.LittleEndian.PutUint16(suffix[2:], uint16(kind))
		split.kindSuffix = suffix
	}
	splits[id] = split
}

func storePair(links map[uint32]mauiLink, id, partner, left, leftSplit, right, rightSplit uint32, amount []byte, date uint32, kind byte) {
	forward, backward := supplementalPair(id, partner, left, leftSplit, right, rightSplit, amount, date, kind)
	links[id] = forward
	links[partner] = backward
}

func quantityCompanion(splitID uint32, item, account uint16, quantity [6]byte) mauiInventoryCompanionRecord {
	return mauiInventoryCompanionRecord{
		split:  mauiInventorySplit{ID: splitID, ItemID: item, AccountID: account, Quantity: quantity},
		itemID: uint32(item),
		valid:  true,
	}
}
