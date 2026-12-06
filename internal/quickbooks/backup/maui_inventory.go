package backup

import (
	"bytes"
	"encoding/binary"
	"strings"
)

// mauiInventoryItem is a live-shaped Group 3 inventory item. The recognized
// header distinguishes inventory from service and non-inventory items. The
// hierarchy flag is retained with the options; parent IDs remain unresolved.
type mauiInventoryItem struct {
	ID             uint32
	Name           string
	Options        uint32
	IncomeAccount  uint16
	AssetAccount   uint16
	COGSAccount    uint16
	OnHandQuantity [6]byte
	ValueCents     int64
}

func decodeMAUIInventoryItem(row []byte) (mauiInventoryItem, bool) {
	var item mauiInventoryItem
	if len(row) < 20 || len(row) > 256 || int(row[0])+1 != len(row) ||
		row[1] != 1 || row[2] != 0x80 || binary.LittleEndian.Uint16(row[7:]) != 3 {
		return item, false
	}
	var scratch [247]byte
	payload := scratch[:len(row)-9]
	for offset, value := range row[9:] {
		payload[offset] = value ^ byte(offset)
	}
	item.ID = binary.LittleEndian.Uint32(row[3:])
	item.Options = binary.LittleEndian.Uint32(payload[3:])
	if item.ID == 0 || payload[0] != 0 || binary.LittleEndian.Uint16(payload[1:]) != 0 ||
		item.Options&^0x40 != 1 || !bytes.HasSuffix(payload, []byte{0xff, 0xff}) {
		return mauiInventoryItem{}, false
	}
	fields := payload[7 : len(payload)-2]
	var preceding uint16
	var hasQuantity bool
	for len(fields) >= 2 {
		tag := binary.LittleEndian.Uint16(fields)
		fields = fields[2:]
		if tag <= preceding {
			return mauiInventoryItem{}, false
		}
		preceding = tag
		var width int
		switch tag {
		case 2, 3, 0x2b:
			width = bytes.IndexByte(fields, 0) + 1
		case 5, 0x1e, 0x1f, 0x26, 0x27, 0x2a, 0x48:
			width = 2
		case 0x28, 0x29:
			width = 4
		case 4, 0x20, 0x21, 0x22, 0x23, 0x24, 0x25:
			width = 6
		}
		if width == 0 || width > len(fields) {
			return mauiInventoryItem{}, false
		}
		switch tag {
		case 2:
			name := mauiText(fields[:width-1])
			item.Name = strings.TrimSpace(name)
		case 5:
			item.IncomeAccount = binary.LittleEndian.Uint16(fields)
		case 0x1e:
			item.AssetAccount = binary.LittleEndian.Uint16(fields)
		case 0x1f:
			item.COGSAccount = binary.LittleEndian.Uint16(fields)
		case 0x20:
			hasQuantity = true
			copy(item.OnHandQuantity[:], fields[:width])
		case 0x21:
			cents, ok := mauiCents(fields[:width])
			if !ok {
				return mauiInventoryItem{}, false
			}
			item.ValueCents = cents
		}
		fields = fields[width:]
	}
	if len(fields) != 0 || item.Name == "" || item.IncomeAccount == 0 || item.AssetAccount == 0 ||
		item.COGSAccount == 0 || !hasQuantity {
		return mauiInventoryItem{}, false
	}
	return item, true
}

type mauiInventorySplit struct {
	ID         uint32
	ItemID     uint16
	AccountID  uint16
	LineCents  int64
	AssetCents int64
	Quantity   [6]byte
	body       [34]byte
}

// decodeMAUIInventorySplit reads a tag 0x0d companion. The 46-byte form
// repeats the 42-byte form's body and appends four opaque bytes in the
// verified snapshots. Index by split ID and treat equal decoded records as
// one companion. Conflicting records for the same ID are ambiguous.
func decodeMAUIInventorySplit(row []byte) (mauiInventorySplit, bool) {
	var split mauiInventorySplit
	if (len(row) != 42 && len(row) != 46) || int(row[0])+1 != len(row) ||
		row[1] != 0x0d || row[2] != 0x80 || row[7] != 0x22 ||
		binary.LittleEndian.Uint16(row[16:]) != 0 {
		return split, false
	}
	split.ID = binary.LittleEndian.Uint32(row[3:])
	split.ItemID = binary.LittleEndian.Uint16(row[8:])
	split.AccountID = binary.LittleEndian.Uint16(row[18:])
	line, lineOK := mauiCents(row[20:26])
	asset, assetOK := mauiCents(row[26:32])
	if split.ID == 0 || split.ItemID == 0 || !lineOK || !assetOK {
		return mauiInventorySplit{}, false
	}
	split.LineCents, split.AssetCents = line, asset
	copy(split.Quantity[:], row[32:38])
	copy(split.body[:], row[8:42])
	return split, true
}

type mauiInventoryMovement struct {
	GroupID           uint32
	SplitID           uint32
	ItemID            uint32
	Quantity          int64
	NativeQuantity    [6]byte
	ImplicitUnit      bool
	DirectAssetCents  int64
	SupplementalCents int64
	AssetAccount      uint16
	COGSAccount       uint16
}

// resolveMAUIInventoryMovement joins a companion to its native split and item.
// Pass the classification of the complete journal chain. The supplemental
// amount affects the item's asset account as stored and its COGS account
// with the opposite sign. The direct asset amount is already in the journal.
func resolveMAUIInventoryMovement(item mauiInventoryItem, companion mauiInventorySplit, split mauiSplit, classification string) (mauiInventoryMovement, bool) {
	if classification != "posting_candidate" || split.ID == 0 || split.group == 0 ||
		companion.ID != split.ID || item.ID == 0 || uint32(companion.ItemID) != item.ID ||
		companion.AccountID != split.AccountID || companion.AccountID == 0 {
		return mauiInventoryMovement{}, false
	}
	var cents int64
	if split.Cents != nil {
		cents = *split.Cents
	}
	if cents != companion.LineCents || (split.AccountID != item.AssetAccount && split.AccountID != item.IncomeAccount) {
		return mauiInventoryMovement{}, false
	}

	quantity, implicit, ok := mauiInventoryMovementQuantity(item, companion)
	if !ok {
		return mauiInventoryMovement{}, false
	}
	var directAsset int64
	if split.AccountID == item.AssetAccount {
		directAsset = cents
	}
	return mauiInventoryMovement{
		GroupID: split.group, SplitID: split.ID, ItemID: item.ID,
		Quantity: quantity, NativeQuantity: companion.Quantity, ImplicitUnit: implicit,
		DirectAssetCents: directAsset, SupplementalCents: companion.AssetCents,
		AssetAccount: item.AssetAccount, COGSAccount: item.COGSAccount,
	}, true
}

func mauiInventoryMovementQuantity(item mauiInventoryItem, companion mauiInventorySplit) (int64, bool, bool) {
	implicit := companion.Quantity == [6]byte{0x11}
	if implicit && companion.AccountID == item.IncomeAccount && companion.LineCents < 0 && companion.AssetCents < 0 {
		// The omitted quantity on this sale layout corresponds to one unit.
		return -1, true, true
	}
	quantity, ok := mauiWholeInventoryQuantity(companion.Quantity)
	return quantity, false, ok
}

// mauiWholeInventoryQuantity accepts the observed explicit whole-unit encodings.
// The original field is retained for callers when its fractional bytes or
// flags fall outside this profile.
func mauiWholeInventoryQuantity(field [6]byte) (int64, bool) {
	if field[1] != 0 || field[2] != 0 {
		return 0, false
	}
	whole := int64(field[3]) | int64(field[4])<<8 | int64(field[5])<<16
	switch field[0] {
	case 1:
		return whole, true
	case 3:
		return -whole, true
	default:
		return 0, false
	}
}
