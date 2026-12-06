package backup

import (
	"context"
	"encoding/binary"
	"maps"
	"slices"
)

const (
	maxMAUIInventoryListRecords = 100_000 // Distinct Group 3 IDs, including other item types.
	maxMAUIInventoryCompanions  = 100_000 // Distinct split IDs.
	mauiInventoryItemSamples    = 32
	mauiInventorySplitSamples   = 24
)

// MAUIInventoryPreview compares recognized journal movements with the native
// item closing fields. Closing matches measure arithmetic agreement. Balance
// verification also requires complete classified input and supported mappings.
type MAUIInventoryPreview struct {
	MAUIInventoryTotals
	InventoryItems                int                     `json:"inventory_items"`
	DecodedItems                  int                     `json:"decoded_items"`
	MappedItems                   int                     `json:"mapped_items"`
	ClosingMatches                int                     `json:"closing_matches"`
	ZeroStockItemsWithoutMoves    int                     `json:"zero_stock_items_without_movements"`
	ItemsMissingMovements         int                     `json:"items_missing_movements"`
	MovementGroups                int                     `json:"movement_groups"`
	SupplementalCostEntries       int                     `json:"supplemental_cost_entries"`
	ImplicitUnitMovements         int                     `json:"implicit_unit_movements"`
	NonpostingCompanions          int                     `json:"nonposting_companions"`
	InvalidItems                  int                     `json:"invalid_items"`
	ConflictingItems              int                     `json:"conflicting_items"`
	InvalidCompanions             int                     `json:"invalid_companions"`
	ConflictingCompanions         int                     `json:"conflicting_companions"`
	UnknownItemCompanions         int                     `json:"unknown_item_companions"`
	UnclassifiedCompanions        int                     `json:"unclassified_companions"`
	UnattributedAssetSplits       int                     `json:"unattributed_asset_splits"`
	UnsupportedClosingQuantities  int                     `json:"unsupported_closing_quantities"`
	UnsupportedMovementQuantities int                     `json:"unsupported_movement_quantities"`
	FractionalClosingQuantities   int                     `json:"fractional_closing_quantities"`
	FractionalMovementQuantities  int                     `json:"fractional_movement_quantities"`
	JournalIncomplete             bool                    `json:"journal_incomplete"`
	Limited                       bool                    `json:"limited,omitempty"`
	BalancesVerified              bool                    `json:"balances_verified"`
	SamplesOmitted                bool                    `json:"samples_omitted,omitempty"`
	Items                         []MAUIInventoryItemRow  `json:"items,omitempty"`
	Movements                     []MAUIInventorySplitRow `json:"movements,omitempty"`
}

// MAUIInventoryTotals sums only supported numeric fields. Unsupported native
// quantities are counted separately. Supplemental COGS is the signed offset
// to supplemental assets. Direct assets are already in the native journal.
type MAUIInventoryTotals struct {
	MovementCount          int   `json:"movement_count"`
	QuantityChange         int64 `json:"quantity_change"`
	DirectAssetCents       int64 `json:"direct_asset_cents,string"`
	SupplementalAssetCents int64 `json:"supplemental_asset_cents,string"`
	SupplementalCOGSCents  int64 `json:"supplemental_cogs_cents,string"`
	AssetChangeCents       int64 `json:"asset_change_cents,string"`
	ClosingQuantity        int64 `json:"closing_quantity"`
	ClosingAssetCents      int64 `json:"closing_asset_cents,string"`
}

type MAUIInventoryItemRow struct {
	MAUIInventoryTotals
	ID                    uint32  `json:"id"`
	Name                  string  `json:"name"`
	IncomeAccountID       uint16  `json:"income_account_id"`
	AssetAccountID        uint16  `json:"asset_account_id"`
	COGSAccountID         uint16  `json:"cogs_account_id"`
	AccountsMapped        bool    `json:"accounts_mapped"`
	NativeClosingQuantity [6]byte `json:"native_closing_quantity"`
	ClosingQuantityKnown  bool    `json:"closing_quantity_known"`
	ClosingValuesMatch    bool    `json:"closing_values_match"`
	RejectedMovements     int     `json:"rejected_movements"`
	ConflictingMovements  bool    `json:"conflicting_movements,omitempty"`
	BalanceStatus         string  `json:"balance_status"`
}

type MAUIInventorySplitRow struct {
	GroupID                uint32 `json:"group_id"`
	SplitID                uint32 `json:"split_id"`
	ItemID                 uint32 `json:"item_id"`
	JournalAccountID       uint16 `json:"journal_account_id"`
	AssetAccountID         uint16 `json:"asset_account_id"`
	COGSAccountID          uint16 `json:"cogs_account_id"`
	Quantity               int64  `json:"quantity"`
	ImplicitUnit           bool   `json:"implicit_unit,omitempty"`
	DirectAssetCents       int64  `json:"direct_asset_cents,string"`
	SupplementalAssetCents int64  `json:"supplemental_asset_cents,string"`
	SupplementalCOGSCents  int64  `json:"supplemental_cogs_cents,string"`
}

// mauiInventoryProbe is filled during the same MAUI inspection scan as the
// journal. It does not post and it does not read an external report.
//
// ReadMAUIInspection wires it in this order:
//  1. Point mauiJournalProbe.inventory at this probe before scanning.
//  2. appendMAUIAccounts calls observe on every frame, before the chart and
//     list filters.
//  3. journal.finish calls observeGroup for every group walkGroup accepts,
//     including groups that are not sampled. Invalid groups and the
//     max-uint32 sentinel are skipped, the same groups finish does not
//     count as decoded.
//  4. After that finish returns, finish runs with the chart accounts and the
//     journal probe. A nil result means the file has no inventory item and
//     no supplemental inventory cost.
//
// Pass the journal probe even when journal.finish returned a nil preview.
// A nil probe means classification was not supplied and cannot verify.
type mauiInventoryProbe struct {
	items                     map[uint32]mauiInventoryListRecord
	companions                map[uint32]mauiInventoryCompanionRecord
	groups                    map[uint32]string
	conflictingCompanionItems map[uint32]bool
	hasCostCompanion          bool
	limited                   bool
}

type mauiInventoryListRecord struct {
	item      mauiInventoryItem
	wire      string // Only for an inventory candidate. Other Group 3 IDs contextualize joins.
	inventory bool
	conflict  bool
}

type mauiInventoryCompanionRecord struct {
	split    mauiInventorySplit
	itemID   uint32
	wire     string
	valid    bool
	conflict bool
}

// observe takes each complete native frame in scanner order, before any
// filter for chart, list, or journal record families.
func (p *mauiInventoryProbe) observe(row []byte) {
	if len(row) < 10 || int(row[0])+1 != len(row) || row[2] != 0x80 {
		return
	}
	switch row[1] {
	case 1:
		p.observeItem(row)
	case 0x0d:
		// Keep full-shaped bodies even with a missing item reference, so
		// they can invalidate a conflicting copy with the same split ID.
		if row[7] == 0x22 && (len(row) == 42 || len(row) == 46 || binary.LittleEndian.Uint16(row[8:]) != 0) {
			p.observeCompanion(row)
		}
	}
}

func (p *mauiInventoryProbe) observeItem(row []byte) {
	if len(row) < 16 || binary.LittleEndian.Uint16(row[7:]) != 3 || row[9] != 0 {
		return
	}
	// The Group 3 payload starts at byte nine and XORs each byte with its offset.
	options := binary.LittleEndian.Uint32(row[12:]) ^ 0x06050403
	itemHeader := row[10] == 1 && row[11] == 2
	inventory := itemHeader && options&^0x40 == 1
	end := len(row) - 2
	if !itemHeader && (row[end]^byte(end-9) != 0xff || row[end+1]^byte(end-8) != 0xff) {
		return
	}
	id := binary.LittleEndian.Uint32(row[3:])
	if current, exists := p.items[id]; exists {
		if (inventory || current.inventory) && (!inventory || !current.inventory || current.wire != string(row)) {
			current.inventory = true
			current.conflict = true
			p.items[id] = current
		}
		return
	}
	if len(p.items) == maxMAUIInventoryListRecords {
		p.limited = true
		return
	}
	if p.items == nil {
		p.items = make(map[uint32]mauiInventoryListRecord)
	}
	record := mauiInventoryListRecord{inventory: inventory}
	if inventory {
		record.wire = string(row)
		record.item, _ = decodeMAUIInventoryItem(row)
	}
	p.items[id] = record
}

func (p *mauiInventoryProbe) observeCompanion(row []byte) {
	id := binary.LittleEndian.Uint32(row[3:])
	// The extended form repeats the 34-byte body with an opaque suffix.
	body := row[8:]
	if len(row) == 46 {
		body = row[8:42]
	}
	if current, exists := p.companions[id]; exists {
		if current.wire != string(body) {
			split, ok := decodeMAUIInventorySplit(row)
			p.hasCostCompanion = p.hasCostCompanion || ok && split.AssetCents != 0
			current.conflict = true
			p.companions[id] = current
			if p.conflictingCompanionItems == nil {
				p.conflictingCompanionItems = make(map[uint32]bool)
			}
			// Both item IDs are 16-bit native references.
			p.conflictingCompanionItems[current.itemID] = true
			p.conflictingCompanionItems[uint32(binary.LittleEndian.Uint16(row[8:]))] = true
		}
		return
	}
	if len(p.companions) == maxMAUIInventoryCompanions {
		p.limited = true
		return
	}
	if p.companions == nil {
		p.companions = make(map[uint32]mauiInventoryCompanionRecord)
	}
	split, valid := decodeMAUIInventorySplit(row)
	p.hasCostCompanion = p.hasCostCompanion || valid && split.AssetCents != 0
	p.companions[id] = mauiInventoryCompanionRecord{
		split: split, itemID: uint32(binary.LittleEndian.Uint16(row[8:])), wire: string(body), valid: valid,
	}
}

// observeGroup records classification only after the full tag 0x31 chain
// passes journal validation. Call for every valid group, independent of sampling.
func (p *mauiInventoryProbe) observeGroup(id uint32, classification string) {
	if len(p.items) == 0 && len(p.companions) == 0 {
		return
	}
	if p.groups == nil {
		p.groups = make(map[uint32]string)
	}
	p.groups[id] = classification
}

// finish runs after journal.finish. The journal index retains full split
// identities; its sampled output cannot be used for reconciliation.
func (p *mauiInventoryProbe) finish(ctx context.Context, accounts []MAUIAccount, journal *mauiJournalProbe) (*MAUIInventoryPreview, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	report := &MAUIInventoryPreview{Limited: p.limited}
	items := make(map[uint32]*MAUIInventoryItemRow)
	assets := make(map[uint16]bool)
	accountTypes := make(map[uint32]string, len(accounts))
	for _, account := range accounts {
		accountTypes[account.ID] = account.NativeType()
	}
	for id, record := range p.items {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if !record.inventory {
			continue
		}
		report.InventoryItems++
		switch {
		case record.conflict:
			report.ConflictingItems++
		case record.item.ID == 0:
			report.InvalidItems++
		default:
			item := record.item
			row := newMAUIInventoryItemRow(item, accountTypes)
			row.ConflictingMovements = p.conflictingCompanionItems[id]
			items[id] = row
			// A native other-current-asset account may be shared by items.
			if accountTypes[uint32(item.AssetAccount)] == "OCASSET" {
				assets[item.AssetAccount] = true
			}
		}
	}

	var splits map[uint32]mauiSplit
	if journal == nil {
		// An empty finished probe records that the scan found no journal
		// records. A nil probe means the caller did not supply that result.
		report.JournalIncomplete = true
	} else {
		splits = journal.splits
		coverage := journal.preview.Splits
		report.JournalIncomplete = coverage.Limited || coverage.OpaqueRecords != 0 ||
			coverage.InvalidRecords != 0 || coverage.UnresolvedGroups != 0 ||
			coverage.CandidateRecords != coverage.DecodedSplits || coverage.DecodedGroups != len(p.groups)
	}
	report.DecodedItems = len(items)
	if err := p.reconcile(ctx, report, items, assets, splits); err != nil {
		return nil, err
	}
	if report.InventoryItems == 0 && !p.hasCostCompanion && !report.Limited {
		return nil, nil
	}

	for _, id := range slices.Sorted(maps.Keys(items)) {
		row := items[id]
		report.summarizeItem(row)
		if len(report.Items) < mauiInventoryItemSamples {
			report.Items = append(report.Items, *row)
		}
	}
	report.SamplesOmitted = report.DecodedItems > len(report.Items) || report.MovementCount > len(report.Movements)
	report.BalancesVerified = report.DecodedItems != 0 && report.ClosingMatches == report.InventoryItems &&
		report.MappedItems == report.InventoryItems && !report.Limited && !report.JournalIncomplete &&
		report.InvalidCompanions == 0 && report.ConflictingCompanions == 0 &&
		report.UnknownItemCompanions == 0 && report.UnclassifiedCompanions == 0 &&
		report.UnsupportedMovementQuantities == 0 && report.UnattributedAssetSplits == 0
	return report, ctx.Err()
}

func newMAUIInventoryItemRow(item mauiInventoryItem, types map[uint32]string) *MAUIInventoryItemRow {
	quantity, known := mauiWholeInventoryQuantity(item.OnHandQuantity)
	return &MAUIInventoryItemRow{
		ID: item.ID, Name: item.Name, IncomeAccountID: item.IncomeAccount,
		AssetAccountID: item.AssetAccount, COGSAccountID: item.COGSAccount,
		AccountsMapped: types[uint32(item.IncomeAccount)] == "INC" &&
			types[uint32(item.AssetAccount)] == "OCASSET" && types[uint32(item.COGSAccount)] == "COGS",
		NativeClosingQuantity: item.OnHandQuantity, ClosingQuantityKnown: known,
		MAUIInventoryTotals: MAUIInventoryTotals{ClosingQuantity: quantity, ClosingAssetCents: item.ValueCents},
	}
}

func (p *mauiInventoryProbe) reconcile(ctx context.Context, report *MAUIInventoryPreview, items map[uint32]*MAUIInventoryItemRow, assets map[uint16]bool, splits map[uint32]mauiSplit) error {
	movementGroups := make(map[uint32]bool)
	attributed := make(map[uint32]bool)
	for _, id := range slices.Sorted(maps.Keys(p.companions)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		record := p.companions[id]
		split := splits[id]
		item := items[record.itemID]
		if record.conflict {
			report.ConflictingCompanions++
			continue
		}
		if item == nil {
			// Known non-inventory rows with no inventory cost or inventory
			// asset evidence do not participate. A valid companion whose
			// item ID never appeared is not one of those rows: zero cost
			// does not explain a missing item record.
			list, found := p.items[record.itemID]
			inventoryEvidence := record.split.AssetCents != 0 || assets[split.AccountID] || list.inventory
			if p.groups[split.group] != "nonposting" &&
				(inventoryEvidence || record.valid && !found && report.InventoryItems != 0) {
				report.UnknownItemCompanions++
			}
			continue
		}
		classification := p.groups[split.group]
		if classification == "nonposting" {
			report.NonpostingCompanions++
			continue
		}
		movement, ok := p.resolve(report, item, record, split, classification)
		if !ok {
			item.RejectedMovements++
			continue
		}
		attributed[id] = true
		movementGroups[movement.GroupID] = true
		item.addMovement(movement)
		if movement.SupplementalCents != 0 {
			report.SupplementalCostEntries++
		}
		if movement.ImplicitUnit {
			report.ImplicitUnitMovements++
		}
		if len(report.Movements) < mauiInventorySplitSamples {
			report.Movements = append(report.Movements, MAUIInventorySplitRow{
				GroupID: movement.GroupID, SplitID: movement.SplitID, ItemID: movement.ItemID, JournalAccountID: split.AccountID,
				AssetAccountID: movement.AssetAccount, COGSAccountID: movement.COGSAccount, Quantity: movement.Quantity, ImplicitUnit: movement.ImplicitUnit,
				DirectAssetCents: movement.DirectAssetCents, SupplementalAssetCents: movement.SupplementalCents, SupplementalCOGSCents: -movement.SupplementalCents,
			})
		}
	}
	report.MovementGroups = len(movementGroups)
	for id, split := range splits {
		if err := ctx.Err(); err != nil {
			return err
		}
		if assets[split.AccountID] && split.Cents != nil && *split.Cents != 0 &&
			p.groups[split.group] != "nonposting" && !attributed[id] {
			report.UnattributedAssetSplits++
		}
	}
	return nil
}

func (p *mauiInventoryProbe) resolve(report *MAUIInventoryPreview, row *MAUIInventoryItemRow, record mauiInventoryCompanionRecord, split mauiSplit, classification string) (mauiInventoryMovement, bool) {
	switch {
	case !record.valid:
		report.InvalidCompanions++
	case classification != "posting_candidate":
		report.UnclassifiedCompanions++
	default:
		item := p.items[row.ID].item
		if _, _, supported := mauiInventoryMovementQuantity(item, record.split); !supported {
			report.UnsupportedMovementQuantities++
			if mauiInventoryFractional(record.split.Quantity) {
				report.FractionalMovementQuantities++
			}
		} else if !row.AccountsMapped {
			return mauiInventoryMovement{}, false
		} else if movement, ok := resolveMAUIInventoryMovement(item, record.split, split, classification); ok {
			return movement, true
		} else {
			report.InvalidCompanions++
		}
	}
	return mauiInventoryMovement{}, false
}

func mauiInventoryFractional(quantity [6]byte) bool {
	return quantity[1] != 0 || quantity[2] != 0
}

func (t *MAUIInventoryTotals) addMovement(m mauiInventoryMovement) {
	t.MovementCount++
	t.QuantityChange += m.Quantity
	t.DirectAssetCents += m.DirectAssetCents
	t.SupplementalAssetCents += m.SupplementalCents
	t.SupplementalCOGSCents -= m.SupplementalCents
	t.AssetChangeCents += m.DirectAssetCents + m.SupplementalCents
}

func (p *MAUIInventoryPreview) summarizeItem(row *MAUIInventoryItemRow) {
	p.MovementCount += row.MovementCount
	p.QuantityChange += row.QuantityChange
	p.DirectAssetCents += row.DirectAssetCents
	p.SupplementalAssetCents += row.SupplementalAssetCents
	p.SupplementalCOGSCents += row.SupplementalCOGSCents
	p.AssetChangeCents += row.AssetChangeCents
	p.ClosingAssetCents += row.ClosingAssetCents
	p.ClosingQuantity += row.ClosingQuantity
	if row.AccountsMapped {
		p.MappedItems++
	}
	if !row.ClosingQuantityKnown {
		p.UnsupportedClosingQuantities++
		if mauiInventoryFractional(row.NativeClosingQuantity) {
			p.FractionalClosingQuantities++
		}
	}
	row.ClosingValuesMatch = row.ClosingQuantityKnown && row.QuantityChange == row.ClosingQuantity &&
		row.AssetChangeCents == row.ClosingAssetCents
	if row.ClosingValuesMatch {
		p.ClosingMatches++
	}
	switch {
	case !row.AccountsMapped:
		row.BalanceStatus = "unmapped_accounts"
	case !row.ClosingQuantityKnown:
		row.BalanceStatus = "unsupported_closing_quantity"
	case row.RejectedMovements != 0 || row.ConflictingMovements:
		row.BalanceStatus = "incomplete_movements"
	case row.MovementCount == 0 && !row.ClosingValuesMatch:
		row.BalanceStatus = "missing_movements"
		p.ItemsMissingMovements++
	case row.MovementCount == 0:
		row.BalanceStatus = "zero_stock_without_movements"
		p.ZeroStockItemsWithoutMoves++
	case row.ClosingValuesMatch:
		row.BalanceStatus = "closing_match"
	default:
		row.BalanceStatus = "closing_mismatch"
	}
}
