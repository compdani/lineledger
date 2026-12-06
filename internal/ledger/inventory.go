package ledger

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

const (
	// CollectionStockLayers and CollectionStockMovements are the FIFO cost
	// layer and movement stores. Other inventory collections are already
	// exported from the QuickBooks reconstruction constants.
	CollectionStockLayers    = access.CollectionStockLayers
	CollectionStockMovements = access.CollectionStockMovements

	inventoryQtyScale = int64(10000)

	inventorySourceAdjustment = "stock_adjustment"

	movementIn           = "in"
	movementOut          = "out"
	movementVoidReversal = "void_reversal"

	costingFIFO            = "fifo"
	costingWeightedAverage = "weighted_average"

	auditActionItemCategoryCreated  = "item_category.created"
	auditActionItemCreated          = "item.created"
	auditActionItemUpdated          = "item.updated"
	auditActionStockAdjustmentDraft = "stock_adjustment.created"
	auditActionStockAdjustmentPost  = "stock_adjustment.posted"
	auditActionStockAdjustmentVoid  = "stock_adjustment.voided"

	auditResourceItemCategory    = "item_category"
	auditResourceItem            = "item"
	auditResourceStockAdjustment = "stock_adjustment"

	maxInventoryLines = 1000
)

// Sentinel errors for inventory commands. Authorization errors from
// internal/access are returned unchanged.
var (
	ErrInvalidInventory          = errors.New("invalid inventory")
	ErrInvalidItemDefaultTaxCode = fmt.Errorf("%w: item default tax code was not found", ErrInvalidInventory)
	ErrItemNotFound              = errors.New("item not found")
	ErrInventoryConflict         = errors.New("inventory conflict")
	ErrInsufficientStock         = errors.New("insufficient stock")
)

var inventoryQtyPattern = regexp.MustCompile(`^-?(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,4})?$`)

var inventoryWriteAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AnySection: []auth.Section{auth.SectionInventory},
}

// Catalog writes use Lists for staff and retain the existing machine policy.
func catalogWriteAuthOptions(actor *access.Principal, options access.CompanyAuthOptions) access.CompanyAuthOptions {
	if actor != nil && actor.Kind == access.ActorStaff {
		options.AnySection = nil
		options.AllSections = []auth.Section{auth.SectionLists}
	}
	return options
}

var inventoryValuationAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AnySection: []auth.Section{auth.SectionInventory, auth.SectionReports},
}

// ItemCategoryInput creates one item category. Names are unique per company
// without regard to case.
type ItemCategoryInput struct {
	Name     string `json:"name"`
	ParentID int64  `json:"parent_id"`
	IsActive *bool  `json:"is_active"`
}

// ItemCategoryResult is the category projection returned after a save.
type ItemCategoryResult struct {
	ParentID int64  `db:"parent_id" json:"parent_id"`
	IsActive bool   `db:"is_active" json:"is_active"`
	ID       int64  `json:"id"`
	Name     string `json:"name"`
	Created  string `json:"created"`
	Updated  string `json:"updated"`
}

// ItemInput is the transport-agnostic item save command.
// ID 0 creates an item. Any other ID replaces the mutable catalog fields.
// Quantity on hand and average cost are server-managed.
//
// Active is explicit: the zero value stores an inactive item.
// ExpectedUpdated is the item's native updated timestamp. Creates reject a
// non-empty value. Updates that change anything must echo the current timestamp.
// A request that already matches the stored item succeeds without writing.
//
// DefaultTaxCodeSet and DefaultSecondaryTaxCodeSet report a v1 default tax
// write. Omitting both from a staff save keeps the stored relations.
// OpeningQty is honored only when inventory tracking is first enabled and
// posts a one-time opening StockAdjustment.
type ItemInput struct {
	Components                 *[]ItemComponentInput `json:"components,omitempty"`
	ID                         int64                 `json:"id"`
	ExpectedUpdated            string                `json:"expected_updated"`
	ItemCategoryID             int64                 `json:"item_category_id"`
	SKU                        string                `json:"sku"`
	Name                       string                `json:"name"`
	Description                string                `json:"description"`
	Type                       string                `json:"type"`
	TrackInventory             bool                  `json:"track_inventory"`
	IncomeAccountID            int64                 `json:"income_account_id"`
	ExpenseAccountID           int64                 `json:"expense_account_id"`
	InventoryAssetAccountID    int64                 `json:"inventory_asset_account_id"`
	COGSAccountID              int64                 `json:"cogs_account_id"`
	DefaultPriceCents          int64                 `json:"default_price_cents"`
	ReorderPoint               string                `json:"reorder_point"`
	Active                     bool                  `json:"active"`
	DefaultTaxCodeID           int64                 `json:"default_tax_code_id"`
	DefaultSecondaryTaxCodeID  int64                 `json:"default_secondary_tax_code_id"`
	DefaultTaxCodeSet          bool                  `json:"-"`
	DefaultSecondaryTaxCodeSet bool                  `json:"-"`
	OpeningQty                 string                `json:"opening_qty"`
	OpeningCostCents           int64                 `json:"opening_cost_cents"`
	AllowInactiveAccounts      bool                  `json:"-"`
}

// ItemResult is the item projection returned after a successful save.
type ItemResult struct {
	Components              []ItemComponent `json:"components,omitempty"`
	ID                      int64           `json:"id"`
	ItemCategoryID          int64           `json:"item_category_id"`
	SKU                     string          `json:"sku"`
	Name                    string          `json:"name"`
	Description             string          `json:"description"`
	Type                    string          `json:"type"`
	TrackInventory          bool            `json:"track_inventory"`
	IncomeAccountID         int64           `json:"income_account_id"`
	ExpenseAccountID        int64           `json:"expense_account_id"`
	InventoryAssetAccountID int64           `json:"inventory_asset_account_id"`
	COGSAccountID           int64           `json:"cogs_account_id"`
	DefaultPriceCents       int64           `json:"default_price_cents"`
	ReorderPoint            string          `json:"reorder_point"`
	QtyOnHand               string          `json:"qty_on_hand"`
	AvgCostCents            int64           `json:"avg_cost_cents"`
	Active                  bool            `json:"active"`
	Created                 string          `json:"created"`
	Updated                 string          `json:"updated"`
}

// StockAdjustmentLineInput is one signed quantity on a draft stock adjustment.
// A missing UnitCostCents is zero.
type StockAdjustmentLineInput struct {
	ClassID       int64  `json:"class_id,omitempty"`
	LocationID    int64  `json:"location_id,omitempty"`
	ItemID        int64  `json:"item_id"`
	QtyChange     string `json:"qty_change"`
	UnitCostCents *int64 `json:"unit_cost_cents"`
	Notes         string `json:"notes,omitempty"`
}

// StockAdjustmentInput creates a draft stock adjustment. Posting applies the
// costing method and the general ledger.
type StockAdjustmentInput struct {
	ID             int64                      `json:"-"`
	AdjustmentNo   string                     `json:"adjustment_no,omitempty"`
	AdjustmentDate string                     `json:"adjustment_date"`
	Reason         string                     `json:"reason"`
	Notes          string                     `json:"notes"`
	Lines          []StockAdjustmentLineInput `json:"lines"`
}

// StockAdjustmentLineResult is one stored adjustment line.
type StockAdjustmentLineResult struct {
	ClassID       int64  `json:"class_id,omitempty"`
	LocationID    int64  `json:"location_id,omitempty"`
	ID            int64  `json:"id"`
	ItemID        int64  `json:"item_id"`
	QtyChange     string `json:"qty_change"`
	UnitCostCents int64  `json:"unit_cost_cents"`
	ValueCents    int64  `json:"value_cents"`
	LineOrder     int    `json:"line_order"`
	Notes         string `json:"notes,omitempty"`
}

// StockAdjustmentResult is a stock adjustment and its lines.
type StockAdjustmentResult struct {
	LineCount      int                         `json:"line_count,omitempty"`
	ID             int64                       `json:"id"`
	AdjustmentNo   string                      `json:"adjustment_no"`
	AdjustmentDate string                      `json:"adjustment_date"`
	Reason         string                      `json:"reason"`
	Notes          string                      `json:"notes"`
	Status         string                      `json:"status"`
	JournalEntryID int64                       `json:"journal_entry_id"`
	PostedAt       string                      `json:"posted_at"`
	VoidedAt       string                      `json:"voided_at"`
	Lines          []StockAdjustmentLineResult `json:"lines"`
	Created        string                      `json:"created"`
	Updated        string                      `json:"updated"`
}

// InventoryLayerView is one open FIFO layer in a valuation report.
type InventoryLayerView struct {
	ID            int64  `json:"id"`
	LayerDate     string `json:"layer_date"`
	QtyInitial    string `json:"qty_initial"`
	QtyRemaining  string `json:"qty_remaining"`
	UnitCostCents int64  `json:"unit_cost_cents"`
	SequenceOrder int64  `json:"sequence_order"`
}

// InventoryValuationItem is one item's on-hand quantity, average cost, and
// remaining layers. TotalValueCents is the net posted movement value.
type InventoryValuationItem struct {
	ID              int64                `json:"id"`
	SKU             string               `json:"sku"`
	Name            string               `json:"name"`
	QtyOnHand       string               `json:"qty_on_hand"`
	AvgCostCents    int64                `json:"avg_cost_cents"`
	TotalValueCents int64                `json:"total_value_cents"`
	Layers          []InventoryLayerView `json:"layers"`
}

// InventoryValuationReport reconciles stock value with the inventory-subtype
// ledger balance through AsOf. DifferenceCents is total valuation minus the
// ledger balance.
type InventoryValuationReport struct {
	AsOf                        string                   `json:"as_of"`
	CostingMethod               string                   `json:"costing_method"`
	Items                       []InventoryValuationItem `json:"items"`
	TotalValuationCents         int64                    `json:"total_valuation_cents"`
	LedgerInventoryBalanceCents int64                    `json:"ledger_inventory_balance_cents"`
	DifferenceCents             int64                    `json:"difference_cents"`
}

type normalizedItem struct {
	id                          int64
	expectedUpdated             string
	categoryID                  int64
	sku                         string
	name                        string
	description                 string
	itemType                    string
	trackInventory              bool
	incomeAccountID             int64
	expenseAccountID            int64
	inventoryAssetAccountID     int64
	cogsAccountID               int64
	defaultPriceCents           int64
	reorderPoint                string
	active                      bool
	defaultTaxPublicID          int64
	defaultSecondaryTaxPublicID int64
	defaultTaxSet               bool
	defaultSecondaryTaxSet      bool
	defaultTaxRecordID          string
	defaultSecondaryTaxRecordID string
	openingQty                  string
	openingCostCents            int64
	allowInactiveAccounts       bool
}

// SaveItemCategory creates one company item category and appends an audit row.
func (s *Service) SaveItemCategory(ctx context.Context, actor *access.Principal, companyID string, input ItemCategoryInput) (ItemCategoryResult, error) {
	var result ItemCategoryResult
	err := s.runInventoryTx(ctx, "item category save", func(txApp core.App) error {
		var err error
		result, err = s.saveItemCategoryInTx(txApp, actor, companyID, input)
		return err
	})
	return result, err
}

// SaveItem creates or fully updates one company item.
func (s *Service) SaveItem(ctx context.Context, actor *access.Principal, companyID string, input ItemInput) (ItemResult, error) {
	var result ItemResult
	err := s.runInventoryTx(ctx, "item save", func(txApp core.App) error {
		var err error
		result, err = s.saveItemInTx(txApp, actor, companyID, input)
		return err
	})
	return result, err
}

// CreateStockAdjustment stores a draft adjustment and its lines. Stock and the
// ledger change only when the draft is posted.
func (s *Service) CreateStockAdjustment(ctx context.Context, actor *access.Principal, companyID string, input StockAdjustmentInput) (StockAdjustmentResult, error) {
	var result StockAdjustmentResult
	err := s.runInventoryTx(ctx, "stock adjustment create", func(txApp core.App) error {
		var err error
		result, err = s.createStockAdjustmentInTx(txApp, actor, companyID, input)
		return err
	})
	return result, err
}

// PostStockAdjustment applies FIFO or weighted-average costing for every line
// and posts the balanced inventory journal inside one transaction.
func (s *Service) PostStockAdjustment(ctx context.Context, actor *access.Principal, companyID string, adjustmentPublicID int64, offsetAccountPublicID int64) (StockAdjustmentResult, error) {
	var result StockAdjustmentResult
	err := s.runInventoryTx(ctx, "stock adjustment post", func(txApp core.App) error {
		var err error
		result, err = s.postStockAdjustmentInTx(txApp, actor, companyID, adjustmentPublicID, offsetAccountPublicID)
		return err
	})
	return result, err
}

// VoidStockAdjustment reverses stock layers, movements, and the posted journal.
func (s *Service) VoidStockAdjustment(ctx context.Context, actor *access.Principal, companyID string, adjustmentPublicID int64) (StockAdjustmentResult, error) {
	var result StockAdjustmentResult
	err := s.runInventoryTx(ctx, "stock adjustment void", func(txApp core.App) error {
		var err error
		result, err = s.voidStockAdjustmentInTx(txApp, actor, companyID, adjustmentPublicID)
		return err
	})
	return result, err
}

// InventoryValuation reports on-hand layers and the stock-to-ledger difference
// through asOf (YYYY-MM-DD). Inventory or reports section access is enough.
func (s *Service) InventoryValuation(ctx context.Context, actor *access.Principal, companyID, asOf string) (InventoryValuationReport, error) {
	var result InventoryValuationReport
	err := s.runInventoryTx(ctx, "inventory valuation", func(txApp core.App) error {
		var err error
		result, err = s.inventoryValuationInTx(txApp, actor, companyID, asOf)
		return err
	})
	return result, err
}

func (s *Service) runInventoryTx(ctx context.Context, label string, fn func(txApp core.App) error) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			return fn(txApp)
		})
		if txErr == nil {
			return nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return txErr
	}
	return fmt.Errorf("%s exhausted retries: %w", label, lastErr)
}

func (s *Service) saveItemCategoryInTx(txApp core.App, actor *access.Principal, companyID string, input ItemCategoryInput) (ItemCategoryResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, catalogWriteAuthOptions(actor, inventoryWriteAuthOptions))
	if err != nil {
		return ItemCategoryResult{}, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return ItemCategoryResult{}, fmt.Errorf("%w: category name is required", ErrInvalidInventory)
	}
	if utf8.RuneCountInString(name) > 255 || strings.ContainsAny(name, "\r\n\x00") {
		return ItemCategoryResult{}, fmt.Errorf("%w: category name must be 255 characters or fewer", ErrInvalidInventory)
	}
	taken, err := itemCategoryNameTaken(txApp, tenant.Company.Id, name)
	if err != nil {
		return ItemCategoryResult{}, err
	}
	if taken {
		return ItemCategoryResult{}, fmt.Errorf("%w: item category name already exists", ErrInventoryConflict)
	}
	parent, err := resolveItemCategory(txApp, tenant.Company.Id, input.ParentID)
	if err != nil {
		return ItemCategoryResult{}, err
	}
	publicID, err := NextSequence(txApp, quickBooksItemCategorySeqScope)
	if err != nil {
		return ItemCategoryResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionItemCategories)
	if err != nil {
		return ItemCategoryResult{}, fmt.Errorf("load %s collection: %w", CollectionItemCategories, err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("name", name)
	rec.Set("parent", parent)
	rec.Set("is_active", input.IsActive == nil || *input.IsActive)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return ItemCategoryResult{}, fmt.Errorf("%w: item category id insert race: %w", errRetryableTxRace, err)
		}
		return ItemCategoryResult{}, fmt.Errorf("create item category: %w", err)
	}
	if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), auditActionItemCategoryCreated, auditResourceItemCategory, rec.Id, map[string]any{
		"id":   publicID,
		"name": name,
	}); err != nil {
		return ItemCategoryResult{}, err
	}
	result := itemCategoryResult(rec)
	result.ParentID = input.ParentID
	return result, nil
}

func (s *Service) saveItemInTx(txApp core.App, actor *access.Principal, companyID string, input ItemInput) (ItemResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, catalogWriteAuthOptions(actor, inventoryWriteAuthOptions))
	if err != nil {
		return ItemResult{}, err
	}
	norm, err := normalizeItemInput(input)
	if err != nil {
		return ItemResult{}, err
	}
	categoryRecID, err := resolveItemCategory(txApp, tenant.Company.Id, norm.categoryID)
	if err != nil {
		return ItemResult{}, err
	}
	accounts, err := resolveCatalogAccounts(txApp, tenant.Company.Id, norm)
	if err != nil {
		return ItemResult{}, err
	}
	if err := resolveItemTaxCodes(txApp, tenant.Company.Id, &norm); err != nil {
		return ItemResult{}, err
	}
	nowUTC := time.Now().UTC()
	if norm.id == 0 {
		created, err := createItem(txApp, tenant, norm, categoryRecID, accounts, nowUTC)
		if err != nil {
			return ItemResult{}, err
		}
		rec, err := findCompanyItem(txApp, tenant.Company.Id, created.ID)
		if err != nil {
			return ItemResult{}, err
		}
		if rec == nil {
			return ItemResult{}, fmt.Errorf("%w: item %d", ErrItemNotFound, created.ID)
		}
		if err := replaceItemComponents(txApp, rec, input.Components); err != nil {
			return ItemResult{}, err
		}
		if err := s.postItemOpeningBalance(txApp, tenant, norm, rec, false); err != nil {
			return ItemResult{}, err
		}
		return itemResult(txApp, rec)
	}
	rec, err := findCompanyItem(txApp, tenant.Company.Id, norm.id)
	if err != nil {
		return ItemResult{}, err
	}
	if rec == nil {
		return ItemResult{}, fmt.Errorf("%w: item %d", ErrItemNotFound, norm.id)
	}
	if input.Components == nil && itemInputMatches(rec, norm, categoryRecID, accounts) {
		return itemResult(txApp, rec)
	}
	if !accountUpdatedMatches(rec, norm.expectedUpdated) {
		return ItemResult{}, fmt.Errorf("%w: stale item update", ErrInventoryConflict)
	}
	wasTracked := rec.GetBool("track_inventory")
	beforeID, _ := int64FromRecord(rec, "public_id")
	applyItemMutation(rec, norm, categoryRecID, accounts)
	advanceAccountUpdated(rec)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return ItemResult{}, fmt.Errorf("%w: item update race: %w", errRetryableTxRace, err)
		}
		return ItemResult{}, fmt.Errorf("update item: %w", err)
	}
	if err := replaceItemComponents(txApp, rec, input.Components); err != nil {
		return ItemResult{}, err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionItemUpdated, auditResourceItem, rec.Id, map[string]any{
		"id":   beforeID,
		"name": rec.GetString("name"),
		"sku":  rec.GetString("sku"),
	}); err != nil {
		return ItemResult{}, err
	}
	if err := s.postItemOpeningBalance(txApp, tenant, norm, rec, wasTracked); err != nil {
		return ItemResult{}, err
	}
	return itemResult(txApp, rec)
}

// postItemOpeningBalance mirrors App\Actions\MasterData\SaveItem: a positive
// opening quantity posts one OpeningBalance stock adjustment only when
// inventory tracking is first enabled on the item. The item cache and cost
// layers therefore change only through the normal stock posting path.
func (s *Service) postItemOpeningBalance(txApp core.App, tenant *access.AuthorizedTenant, norm normalizedItem, item *core.Record, wasTracked bool) error {
	if !norm.trackInventory || wasTracked || norm.openingQty == "" {
		return nil
	}
	micros, err := parseQtyMicros(norm.openingQty)
	if err != nil {
		return err
	}
	if micros <= 0 {
		return nil
	}
	equity, err := findOpeningBalanceEquityAccount(txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	if equity == nil {
		return fmt.Errorf("%w: opening balance equity account is missing", ErrInvalidInventory)
	}
	equityID, err := int64FromRecord(equity, "public_id")
	if err != nil {
		return err
	}
	itemID, err := int64FromRecord(item, "public_id")
	if err != nil {
		return err
	}
	cost := norm.openingCostCents
	adjustment, err := createAuthorizedStockAdjustment(txApp, tenant, StockAdjustmentInput{
		AdjustmentDate: string(companyToday(tenant.Company, time.Now().UTC())),
		Reason:         "opening_balance",
		Notes:          "Opening balance for " + item.GetString("name"),
		Lines: []StockAdjustmentLineInput{{
			ItemID:        itemID,
			QtyChange:     norm.openingQty,
			UnitCostCents: &cost,
		}},
	})
	if err != nil {
		return err
	}
	_, err = postAuthorizedStockAdjustment(txApp, tenant, adjustment.ID, equityID)
	return err
}

func createItem(txApp core.App, tenant *access.AuthorizedTenant, norm normalizedItem, categoryRecID string, accounts itemAccountIDs, nowUTC time.Time) (ItemResult, error) {
	publicID, err := NextSequence(txApp, quickBooksItemSeqScope)
	if err != nil {
		return ItemResult{}, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionItems)
	if err != nil {
		return ItemResult{}, fmt.Errorf("load %s collection: %w", CollectionItems, err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("qty_on_hand", "0")
	rec.Set("avg_cost_cents", int64(0))
	applyItemMutation(rec, norm, categoryRecID, accounts)
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return ItemResult{}, fmt.Errorf("%w: item id insert race: %w", errRetryableTxRace, err)
		}
		return ItemResult{}, fmt.Errorf("create item: %w", err)
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionItemCreated, auditResourceItem, rec.Id, map[string]any{
		"id":   publicID,
		"name": norm.name,
		"sku":  norm.sku,
		"type": norm.itemType,
	}); err != nil {
		return ItemResult{}, err
	}
	return itemResult(txApp, rec)
}

func (s *Service) createStockAdjustmentInTx(txApp core.App, actor *access.Principal, companyID string, input StockAdjustmentInput) (StockAdjustmentResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, stockAdjustmentWriteAuth(actor))
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	return createAuthorizedStockAdjustment(txApp, tenant, input)
}

func createAuthorizedStockAdjustment(txApp core.App, tenant *access.AuthorizedTenant, input StockAdjustmentInput) (StockAdjustmentResult, error) {
	date, err := ParseDateOnly(strings.TrimSpace(input.AdjustmentDate))
	if err != nil {
		return StockAdjustmentResult{}, fmt.Errorf("%w: adjustment date", ErrInvalidInventory)
	}
	reason := strings.TrimSpace(input.Reason)
	if !validStockAdjustmentReason(reason) {
		return StockAdjustmentResult{}, fmt.Errorf("%w: reason must be opening_balance, shrinkage, damage, recount, write_off, or other", ErrInvalidInventory)
	}
	notes := strings.TrimSpace(input.Notes)
	if len(notes) > maxLongTextBytes || strings.ContainsRune(notes, '\x00') {
		return StockAdjustmentResult{}, fmt.Errorf("%w: notes are too long", ErrInvalidInventory)
	}
	if len(input.Lines) == 0 || len(input.Lines) > maxInventoryLines {
		return StockAdjustmentResult{}, fmt.Errorf("%w: a stock adjustment needs between 1 and %d lines", ErrInvalidInventory, maxInventoryLines)
	}
	type preparedLine struct {
		item            *core.Record
		qty             string
		unitCost        int64
		value           int64
		notes           string
		class, location string
	}
	prepared := make([]preparedLine, 0, len(input.Lines))
	for i, line := range input.Lines {
		item, err := findCompanyItem(txApp, tenant.Company.Id, line.ItemID)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		if item == nil {
			return StockAdjustmentResult{}, fmt.Errorf("%w: item %d", ErrItemNotFound, line.ItemID)
		}
		if !item.GetBool("track_inventory") {
			return StockAdjustmentResult{}, fmt.Errorf("%w: item %d does not track inventory", ErrInvalidInventory, line.ItemID)
		}
		micros, err := parseQtyMicros(line.QtyChange)
		if err != nil || micros == 0 {
			return StockAdjustmentResult{}, fmt.Errorf("%w: line %d quantity must be a non-zero decimal", ErrInvalidInventory, i+1)
		}
		qtyText, err := formatQtyMicros(micros)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		var unit, value int64
		if line.UnitCostCents != nil {
			unit = *line.UnitCostCents
			if unit < 0 || unit > MaxSafeCents {
				return StockAdjustmentResult{}, fmt.Errorf("%w: line %d unit cost is out of range", ErrInvalidInventory, i+1)
			}
		}
		if micros > 0 {
			value, err = qtyValueCents(micros, unit)
			if err != nil {
				return StockAdjustmentResult{}, fmt.Errorf("%w: line %d value", ErrInvalidInventory, i+1)
			}
		}
		lineNotes := strings.TrimSpace(line.Notes)
		if utf8.RuneCountInString(lineNotes) > 1000 || strings.ContainsRune(lineNotes, 0) {
			return StockAdjustmentResult{}, fmt.Errorf("%w: line %d notes are invalid", ErrInvalidInventory, i+1)
		}
		class, location, _, err := resolveBankingDimensions(txApp, tenant.Company.Id, line.ClassID, line.LocationID, 0, i+1)
		if err != nil {
			return StockAdjustmentResult{}, fmt.Errorf("%w: line %d has an invalid class or location", ErrInvalidInventory, i+1)
		}
		prepared = append(prepared, preparedLine{item: item, qty: qtyText, unitCost: unit, value: value, notes: lineNotes, class: class, location: location})
	}

	adjNo := strings.TrimSpace(input.AdjustmentNo)
	var rec *core.Record
	if input.ID == 0 {
		if utf8.RuneCountInString(adjNo) > maxEntryNoRunes {
			return StockAdjustmentResult{}, fmt.Errorf("%w: stock adjustment number is too long", ErrInvalidInventory)
		}
		if adjNo == "" {
			seq, err := NextSequence(txApp, "stock_adjustments.no:"+tenant.Company.Id)
			if err != nil {
				return StockAdjustmentResult{}, err
			}
			adjNo = fmt.Sprintf("ADJ-%06d", seq)
		}
		publicID, err := NextSequence(txApp, quickBooksStockAdjSeqScope)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionStockAdjustments)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", publicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("adjustment_no", adjNo)
	} else {
		rec, err = findCompanyAdjustment(txApp, tenant.Company.Id, input.ID)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		if rec == nil {
			return StockAdjustmentResult{}, ErrItemNotFound
		}
		if rec.GetString("status") != "draft" {
			return StockAdjustmentResult{}, fmt.Errorf("%w: only a draft stock adjustment can be edited", ErrInventoryConflict)
		}
		adjNo = rec.GetString("adjustment_no")
		if _, err := txApp.DB().NewQuery("DELETE FROM stock_adjustment_lines WHERE company = {:company} AND stock_adjustment = {:id}").
			Bind(dbx.Params{"company": tenant.Company.Id, "id": rec.Id}).Execute(); err != nil {
			return StockAdjustmentResult{}, err
		}
	}
	publicID := rec.GetInt64("public_id")
	rec.Set("adjustment_date", string(date))
	rec.Set("reason", reason)
	rec.Set("notes", notes)
	rec.Set("status", "draft")
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return StockAdjustmentResult{}, fmt.Errorf("%w: stock adjustment number already exists", ErrInvalidInventory)
		}
		return StockAdjustmentResult{}, fmt.Errorf("create stock adjustment: %w", err)
	}
	lineCol, err := txApp.FindCollectionByNameOrId(CollectionStockAdjustmentLines)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	for i, line := range prepared {
		lineID, err := NextSequence(txApp, quickBooksStockAdjLineSeqScope)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		row := core.NewRecord(lineCol)
		row.Set("public_id", lineID)
		row.Set("company", tenant.Company.Id)
		row.Set("stock_adjustment", rec.Id)
		row.Set("item", line.item.Id)
		row.Set("qty_change", line.qty)
		row.Set("unit_cost_cents", line.unitCost)
		row.Set("value_cents", line.value)
		row.Set("line_order", i)
		row.Set("notes", line.notes)
		row.Set("class", line.class)
		row.Set("location", line.location)
		if err := txApp.Save(row); err != nil {
			return StockAdjustmentResult{}, fmt.Errorf("create stock adjustment line: %w", err)
		}
	}
	action := auditActionStockAdjustmentDraft
	if input.ID != 0 {
		action = "stock_adjustment.updated"
	}
	if err := writeDocumentAuditRow(txApp, tenant, time.Now().UTC(), action, auditResourceStockAdjustment, rec.Id, map[string]any{
		"id":              publicID,
		"adjustment_no":   adjNo,
		"adjustment_date": string(date),
		"reason":          reason,
		"lines":           len(prepared),
	}); err != nil {
		return StockAdjustmentResult{}, err
	}
	return loadStockAdjustmentResult(txApp, tenant.Company.Id, rec)
}

func (s *Service) postStockAdjustmentInTx(txApp core.App, actor *access.Principal, companyID string, adjustmentPublicID, offsetAccountPublicID int64) (StockAdjustmentResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, stockAdjustmentWriteAuth(actor))
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	return postAuthorizedStockAdjustment(txApp, tenant, adjustmentPublicID, offsetAccountPublicID)
}

func postAuthorizedStockAdjustment(txApp core.App, tenant *access.AuthorizedTenant, adjustmentPublicID, offsetAccountPublicID int64) (StockAdjustmentResult, error) {
	if adjustmentPublicID <= 0 || offsetAccountPublicID < 0 {
		return StockAdjustmentResult{}, fmt.Errorf("%w: adjustment id or offset account is invalid", ErrInvalidInventory)
	}
	adj, err := findCompanyAdjustment(txApp, tenant.Company.Id, adjustmentPublicID)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	if adj == nil {
		return StockAdjustmentResult{}, fmt.Errorf("%w: stock adjustment %d", ErrItemNotFound, adjustmentPublicID)
	}
	status := strings.TrimSpace(adj.GetString("status"))
	if status != "draft" {
		return StockAdjustmentResult{}, fmt.Errorf("%w: only a draft stock adjustment can be posted", ErrInventoryConflict)
	}
	adjDate, err := ParseDateOnly(strings.TrimSpace(adj.GetString("adjustment_date")))
	if err != nil {
		return StockAdjustmentResult{}, fmt.Errorf("%w: adjustment date", ErrInvalidInventory)
	}
	if err := enforceCompanyLockDate(tenant.Company, adjDate); err != nil {
		return StockAdjustmentResult{}, err
	}
	method, err := companyCostingMethod(tenant.Company)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	var selectedOffset *core.Record
	if offsetAccountPublicID != 0 {
		selectedOffset, err = findCompanyAccount(txApp, tenant.Company.Id, offsetAccountPublicID)
		if err != nil || selectedOffset == nil || !selectedOffset.GetBool("is_active") {
			return StockAdjustmentResult{}, fmt.Errorf("%w: offset account %d was not found", ErrInvalidInventory, offsetAccountPublicID)
		}
	}
	book, err := loadAccountBook(context.Background(), txApp, tenant.Company.Id)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	lines, err := loadAdjustmentLineRecords(txApp, tenant.Company.Id, adj.Id)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	if len(lines) == 0 {
		return StockAdjustmentResult{}, fmt.Errorf("%w: stock adjustment has no lines", ErrInvalidInventory)
	}

	nets := map[inventoryPairKey]int64{}
	assets := map[string]*core.Record{}
	nowUTC := time.Now().UTC()
	for _, line := range lines {
		item, err := txApp.FindRecordById(CollectionItems, line.GetString("item"))
		if err != nil || item.GetString("company") != tenant.Company.Id || itemDeleted(item) {
			return StockAdjustmentResult{}, fmt.Errorf("%w: adjustment line item", ErrItemNotFound)
		}
		if !item.GetBool("track_inventory") {
			return StockAdjustmentResult{}, fmt.Errorf("%w: item %s does not track inventory", ErrInvalidInventory, item.GetString("name"))
		}
		micros, err := parseQtyMicros(line.GetString("qty_change"))
		if err != nil || micros == 0 {
			return StockAdjustmentResult{}, fmt.Errorf("%w: stored quantity", ErrInvalidInventory)
		}
		var signedValue int64
		if micros > 0 {
			unit, err := int64FromRecord(line, "unit_cost_cents")
			if err != nil || unit < 0 {
				return StockAdjustmentResult{}, fmt.Errorf("%w: stored unit cost", ErrInvalidInventory)
			}
			signedValue, err = applyInboundStockForSource(txApp, tenant.Company.Id, item, method, string(adjDate), inventorySourceAdjustment, adj.Id, micros, unit, stockMovementDetails{line: line.Id, notes: adj.GetString("notes")})
			if err != nil {
				return StockAdjustmentResult{}, err
			}
		} else {
			signedValue, err = applyOutboundStockForSource(txApp, tenant.Company.Id, item, method, string(adjDate), inventorySourceAdjustment, adj.Id, -micros, stockMovementDetails{line: line.Id, notes: adj.GetString("notes")})
			if err != nil {
				return StockAdjustmentResult{}, err
			}
		}
		line.Set("value_cents", signedValue)
		if err := txApp.Save(line); err != nil {
			return StockAdjustmentResult{}, fmt.Errorf("update stock adjustment line value: %w", err)
		}
		assetID := item.GetString("inventory_asset_account")
		if assetID == "" {
			assetID = tenant.Company.GetString("default_inventory_asset_account")
		}
		asset := book.byID[assetID]
		if assetID == "" {
			asset, err = resolveInventoryAssetAccount(txApp, tenant.Company.Id, item)
			if err != nil {
				return StockAdjustmentResult{}, err
			}
		}
		if asset == nil || !asset.GetBool("is_active") || !isCompanyHomeCurrency(tenant.Company, asset.GetString("currency_code")) {
			return StockAdjustmentResult{}, fmt.Errorf("%w: configure an inventory asset account", ErrInvalidInventory)
		}
		offset := selectedOffset
		if offset == nil {
			offset = stockAdjustmentOffset(book, tenant.Company, item, adj)
		}
		if offset == nil || !offset.GetBool("is_active") || !isCompanyHomeCurrency(tenant.Company, offset.GetString("currency_code")) {
			return StockAdjustmentResult{}, fmt.Errorf("%w: configure a stock adjustment counter-account", ErrInvalidInventory)
		}

		if asset.Id == offset.Id {
			return StockAdjustmentResult{}, fmt.Errorf("%w: offset account must differ from the inventory asset account", ErrInvalidInventory)
		}
		key := inventoryPairKey{asset: asset.Id, offset: offset.Id, class: line.GetString("class"), location: line.GetString("location")}
		nets[key], err = addSafe(nets[key], signedValue)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		assets[asset.Id], assets[offset.Id] = asset, offset
	}

	journalLines := make([]subledgerJournalLine, 0, len(nets)*2)
	keys := make([]inventoryPairKey, 0, len(nets))
	for key, net := range nets {
		if net != 0 {
			keys = append(keys, key)
		}
	}
	sortPairKeys(keys)
	memo := fmt.Sprintf("Stock adjustment %s — %s", adj.GetString("adjustment_no"), stockAdjustmentReasonLabel(adj.GetString("reason")))
	for _, key := range keys {
		net := nets[key]
		abs := net
		if abs < 0 {
			abs = -abs
		}
		asset, offset := assets[key.asset], assets[key.offset]
		if net > 0 {
			journalLines = append(journalLines,
				subledgerJournalLine{account: asset, debit: abs, memo: memo, class: key.class, location: key.location},
				subledgerJournalLine{account: offset, credit: abs, memo: memo, class: key.class, location: key.location},
			)
		} else {
			journalLines = append(journalLines,
				subledgerJournalLine{account: offset, debit: abs, memo: memo, class: key.class, location: key.location},
				subledgerJournalLine{account: asset, credit: abs, memo: memo, class: key.class, location: key.location},
			)
		}
	}
	if len(journalLines) > 0 {
		entry, _, _, _, err := postSubledgerJournalWithSourceInTx(txApp, tenant, adjDate, memo, inventorySourceAdjustment, adj.Id, adjustmentPublicID, true, journalLines, nowUTC)
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, entry); err != nil {
			return StockAdjustmentResult{}, err
		}
		adj.Set("journal_entry", entry.Id)
	}
	adj.Set("status", "posted")
	adj.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		adj.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(adj); err != nil {
		return StockAdjustmentResult{}, fmt.Errorf("mark stock adjustment posted: %w", err)
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionStockAdjustmentPost, auditResourceStockAdjustment, adj.Id, map[string]any{
		"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, adj.GetString("journal_entry")),
		"id":               adjustmentPublicID,
		"adjustment_no":    adj.GetString("adjustment_no"),
		"costing":          method,
		"reason":           adj.GetString("reason"),
		"status":           "posted",
	}); err != nil {
		return StockAdjustmentResult{}, err
	}
	return loadStockAdjustmentResult(txApp, tenant.Company.Id, adj)
}

func (s *Service) voidStockAdjustmentInTx(txApp core.App, actor *access.Principal, companyID string, adjustmentPublicID int64) (StockAdjustmentResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, stockAdjustmentWriteAuth(actor))
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	if adjustmentPublicID <= 0 {
		return StockAdjustmentResult{}, fmt.Errorf("%w: adjustment is required", ErrInvalidInventory)
	}
	adj, err := findCompanyAdjustment(txApp, tenant.Company.Id, adjustmentPublicID)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	if adj == nil {
		return StockAdjustmentResult{}, fmt.Errorf("%w: stock adjustment %d", ErrItemNotFound, adjustmentPublicID)
	}
	if strings.TrimSpace(adj.GetString("status")) != "posted" {
		return StockAdjustmentResult{}, fmt.Errorf("%w: only a posted stock adjustment can be voided", ErrInventoryConflict)
	}
	method, err := companyCostingMethod(tenant.Company)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	nowUTC := time.Now().UTC()
	if err := reverseStockForSource(txApp, tenant.Company.Id, method, inventorySourceAdjustment, adj.Id, string(companyToday(tenant.Company, nowUTC)), "Void of adjustment "+adj.GetString("adjustment_no")); err != nil {
		return StockAdjustmentResult{}, err
	}
	if journalID := strings.TrimSpace(adj.GetString("journal_entry")); journalID != "" {
		memo := fmt.Sprintf("Void of stock adjustment %s", adj.GetString("adjustment_no"))
		if _, err := voidSubledgerJournalInTx(txApp, tenant, journalID, memo, nowUTC); err != nil {
			return StockAdjustmentResult{}, err
		}
	}
	adj.Set("status", "voided")
	stampDocumentVoid(adj, tenant, nowUTC)
	if err := txApp.Save(adj); err != nil {
		return StockAdjustmentResult{}, fmt.Errorf("mark stock adjustment voided: %w", err)
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionStockAdjustmentVoid, auditResourceStockAdjustment, adj.Id, map[string]any{
		"id":            adjustmentPublicID,
		"adjustment_no": adj.GetString("adjustment_no"),
		"status":        "voided",
	}); err != nil {
		return StockAdjustmentResult{}, err
	}
	return loadStockAdjustmentResult(txApp, tenant.Company.Id, adj)
}

func (s *Service) inventoryValuationInTx(txApp core.App, actor *access.Principal, companyID, asOf string) (InventoryValuationReport, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, inventoryValuationAuthOptions)
	if err != nil {
		return InventoryValuationReport{}, err
	}
	asOf = strings.TrimSpace(asOf)
	parsed, err := ParseDateOnly(asOf)
	if err != nil {
		return InventoryValuationReport{}, fmt.Errorf("%w: as_of must be YYYY-MM-DD", ErrInvalidInventory)
	}
	method, err := companyCostingMethod(tenant.Company)
	if err != nil {
		return InventoryValuationReport{}, err
	}
	items, err := txApp.FindRecordsByFilter(
		CollectionItems,
		"company = {:company} && deleted_at = '' && track_inventory = true",
		"public_id",
		5000,
		0,
		dbx.Params{"company": tenant.Company.Id},
	)
	if err != nil {
		return InventoryValuationReport{}, fmt.Errorf("load items for valuation: %w", err)
	}
	report := InventoryValuationReport{
		AsOf:          string(parsed),
		CostingMethod: method,
		Items:         make([]InventoryValuationItem, 0, len(items)),
	}
	var total int64
	for _, item := range items {
		publicID, err := int64FromRecord(item, "public_id")
		if err != nil {
			return InventoryValuationReport{}, err
		}
		movements, err := stockMovementsThrough(txApp, tenant.Company.Id, item.Id, string(parsed))
		if err != nil {
			return InventoryValuationReport{}, err
		}
		value, quantity, layers, err := valuationThrough(txApp, tenant.Company.Id, item.Id, string(parsed), movements)
		if err != nil {
			return InventoryValuationReport{}, err
		}
		var avg int64
		if method == costingWeightedAverage {
			_, avg, err = weightedAverageFromMovements(movements)
		} else if quantity > 0 {
			num := new(big.Int).Mul(big.NewInt(value), big.NewInt(inventoryQtyScale))
			avg, err = roundDivHalfAway(num, quantity)
		}
		if err != nil {
			return InventoryValuationReport{}, err
		}
		total, err = addSafe(total, value)
		if err != nil {
			return InventoryValuationReport{}, err
		}
		qty, err := formatQtyMicros(quantity)
		if err != nil {
			return InventoryValuationReport{}, err
		}
		report.Items = append(report.Items, InventoryValuationItem{
			ID:              publicID,
			SKU:             item.GetString("sku"),
			Name:            item.GetString("name"),
			QtyOnHand:       qty,
			AvgCostCents:    avg,
			TotalValueCents: value,
			Layers:          layers,
		})
	}
	ledgerBalance, err := inventoryLedgerBalance(txApp, tenant.Company.Id, string(parsed))
	if err != nil {
		return InventoryValuationReport{}, err
	}
	report.TotalValuationCents = total
	report.LedgerInventoryBalanceCents = ledgerBalance
	diff, err := addSafe(total, -ledgerBalance)
	if err != nil {
		return InventoryValuationReport{}, err
	}
	report.DifferenceCents = diff
	return report, nil
}

func applyInboundStockForSource(txApp core.App, companyID string, item *core.Record, method, layerDate, sourceKind, sourceID string, qtyMicros, unitCost int64, details stockMovementDetails) (int64, error) {
	if qtyMicros <= 0 {
		return 0, fmt.Errorf("%w: inbound quantity must be positive", ErrInvalidInventory)
	}
	value, err := qtyValueCents(qtyMicros, unitCost)
	if err != nil {
		return 0, err
	}
	qtyText, err := formatQtyMicros(qtyMicros)
	if err != nil {
		return 0, err
	}
	seq, err := nextStockSequence(txApp, CollectionStockLayers, companyID, item.Id)
	if err != nil {
		return 0, err
	}
	layerCol, err := txApp.FindCollectionByNameOrId(CollectionStockLayers)
	if err != nil {
		return 0, err
	}
	layerID, err := NextSequence(txApp, "stock_layers.public_id")
	if err != nil {
		return 0, err
	}
	layer := core.NewRecord(layerCol)
	layer.Set("public_id", layerID)
	layer.Set("company", companyID)
	layer.Set("item", item.Id)
	layer.Set("layer_date", layerDate)
	layer.Set("source_kind", sourceKind)
	layer.Set("source_id", sourceID)
	layer.Set("qty_initial", qtyText)
	layer.Set("qty_remaining", qtyText)
	layer.Set("unit_cost_cents", unitCost)
	layer.Set("sequence_order", seq)
	if err := txApp.Save(layer); err != nil {
		return 0, fmt.Errorf("create stock layer: %w", err)
	}
	if err := saveStockMovement(txApp, companyID, item.Id, layer.Id, layerDate, movementIn, sourceKind, sourceID, qtyText, unitCost, value, "", details); err != nil {
		return 0, err
	}
	if method == costingWeightedAverage {
		onHand, err := parseQtyMicros(blankQty(item.GetString("qty_on_hand")))
		if err != nil {
			return 0, err
		}
		avg, err := weightedAvgCents(onHand, item.GetInt64("avg_cost_cents"), qtyMicros, value)
		if err != nil {
			return 0, err
		}
		if err := saveItemStockCache(txApp, item, onHand+qtyMicros, avg); err != nil {
			return 0, err
		}
	} else if err := recomputeItemStock(txApp, companyID, item, method); err != nil {
		return 0, err
	}
	return value, nil
}

func applyOutboundStockForSource(txApp core.App, companyID string, item *core.Record, method, moveDate, sourceKind, sourceID string, qtyMicros int64, details stockMovementDetails) (int64, error) {
	if qtyMicros <= 0 {
		return 0, fmt.Errorf("%w: outbound quantity must be positive", ErrInvalidInventory)
	}
	layers, err := loadItemLayers(txApp, companyID, item.Id)
	if err != nil {
		return 0, err
	}
	type slice struct {
		layer *core.Record
		take  int64
		unit  int64
		rem   int64
	}
	var available int64
	open := make([]slice, 0, len(layers))
	for _, layer := range layers {
		rem, err := parseQtyMicros(layer.GetString("qty_remaining"))
		if err != nil || rem <= 0 {
			continue
		}
		unit, err := int64FromRecord(layer, "unit_cost_cents")
		if err != nil || unit < 0 {
			return 0, fmt.Errorf("%w: stored layer cost", ErrInvalidInventory)
		}
		available += rem
		open = append(open, slice{layer: layer, unit: unit, rem: rem})
	}
	if available < qtyMicros {
		return 0, fmt.Errorf("%w: item %s", ErrInsufficientStock, item.GetString("name"))
	}
	need := qtyMicros
	chosen := make([]slice, 0, len(open))
	for i := range open {
		if need == 0 {
			break
		}
		take := open[i].rem
		if take > need {
			take = need
		}
		chosen = append(chosen, slice{layer: open[i].layer, take: take, unit: open[i].unit, rem: open[i].rem})
		need -= take
	}
	if need != 0 {
		return 0, fmt.Errorf("%w: item %s", ErrInsufficientStock, item.GetString("name"))
	}

	var totalCost int64
	costs := make([]int64, len(chosen))
	if method == costingWeightedAverage {
		onHand, err := parseQtyMicros(blankQty(item.GetString("qty_on_hand")))
		if err != nil {
			return 0, err
		}
		if onHand < qtyMicros {
			return 0, fmt.Errorf("%w: item %s", ErrInsufficientStock, item.GetString("name"))
		}
		avg, err := int64FromRecord(item, "avg_cost_cents")
		if err != nil || avg < 0 {
			avg = 0
		}
		totalCost, err = qtyValueCents(qtyMicros, avg)
		if err != nil {
			return 0, err
		}
		remaining := totalCost
		for i, sl := range chosen {
			last := i == len(chosen)-1
			var cost int64
			if last {
				cost = remaining
			} else {
				num := new(big.Int).Mul(big.NewInt(totalCost), big.NewInt(sl.take))
				cost, err = roundDivHalfAway(num, qtyMicros)
				if err != nil || cost > remaining {
					cost = remaining
				}
				remaining -= cost
			}
			costs[i] = cost
			chosen[i].unit = avg
		}
	} else {
		for i, sl := range chosen {
			cost, err := qtyValueCents(sl.take, sl.unit)
			if err != nil {
				return 0, err
			}
			costs[i] = cost
			totalCost, err = addSafe(totalCost, cost)
			if err != nil {
				return 0, err
			}
		}
	}

	for i, sl := range chosen {
		nextRem, err := formatQtyMicros(sl.rem - sl.take)
		if err != nil {
			return 0, err
		}
		sl.layer.Set("qty_remaining", nextRem)
		if err := txApp.Save(sl.layer); err != nil {
			return 0, fmt.Errorf("update stock layer: %w", err)
		}
		qtyText, err := formatQtyMicros(-sl.take)
		if err != nil {
			return 0, err
		}
		if err := saveStockMovement(txApp, companyID, item.Id, sl.layer.Id, moveDate, movementOut, sourceKind, sourceID, qtyText, sl.unit, -costs[i], "", details); err != nil {
			return 0, err
		}
	}
	if method == costingWeightedAverage {
		if err := saveItemStockCache(txApp, item, available-qtyMicros, item.GetInt64("avg_cost_cents")); err != nil {
			return 0, err
		}
	} else if err := recomputeItemStock(txApp, companyID, item, method); err != nil {
		return 0, err
	}
	return -totalCost, nil
}

func reverseStockForSource(txApp core.App, companyID, method, sourceKind, sourceID, reversalDate, reversalNotes string) error {
	var movements []*core.Record
	err := txApp.RecordQuery(CollectionStockMovements).Where(dbx.NewExp(`
		company = {:company} AND source_kind = {:kind}
		AND source_id = {:source} AND movement_type != 'void_reversal'
		AND NOT EXISTS (
			SELECT 1 FROM stock_movements reversal
			WHERE reversal.company = stock_movements.company AND reversal.reversal_of_movement = stock_movements.id
		)
	`, dbx.Params{"company": companyID, "kind": sourceKind, "source": sourceID})).
		OrderBy("public_id DESC").All(&movements)
	if err != nil {
		return fmt.Errorf("load stock movements to void: %w", err)
	}
	touched := map[string]*core.Record{}
	for _, movement := range movements {
		qty, err := parseQtyMicros(movement.GetString("qty_change"))
		if err != nil || qty == 0 {
			return fmt.Errorf("%w: stored movement quantity", ErrInvalidInventory)
		}
		layerID := strings.TrimSpace(movement.GetString("stock_layer"))
		if layerID == "" {
			return fmt.Errorf("%w: stock movement is missing its layer", ErrInventoryConflict)
		}
		layer, err := txApp.FindRecordById(CollectionStockLayers, layerID)
		if err != nil || layer.GetString("company") != companyID {
			return fmt.Errorf("%w: stock layer for void", ErrInventoryConflict)
		}
		remaining, err := parseQtyMicros(blankQty(layer.GetString("qty_remaining")))
		if err != nil {
			return err
		}
		initial, err := parseQtyMicros(layer.GetString("qty_initial"))
		if err != nil {
			return err
		}
		if qty > 0 {
			if remaining != initial {
				return fmt.Errorf("%w: inbound layer has already been consumed", ErrInventoryConflict)
			}
			layer.Set("qty_remaining", "0")
		} else {
			restored := remaining + (-qty)
			if restored > initial {
				return fmt.Errorf("%w: restoring a layer would exceed its original quantity", ErrInventoryConflict)
			}
			text, err := formatQtyMicros(restored)
			if err != nil {
				return err
			}
			layer.Set("qty_remaining", text)
		}
		if err := txApp.Save(layer); err != nil {
			return fmt.Errorf("restore stock layer: %w", err)
		}
		value, err := int64FromRecord(movement, "value_cents")
		if err != nil {
			return err
		}
		unit, err := int64FromRecord(movement, "unit_cost_cents")
		if err != nil || unit < 0 {
			unit = 0
		}
		negQty, err := formatQtyMicros(-qty)
		if err != nil {
			return err
		}
		negValue, err := addSafe(0, -value)
		if err != nil {
			return err
		}
		date := reversalDate
		if date == "" {
			date = movement.GetString("movement_date")
		}
		notes := reversalNotes
		if notes == "" {
			notes = fmt.Sprintf("Reversal of movement %d", movement.GetInt64("public_id"))
		}
		details := stockMovementDetails{line: movement.GetString("source_line_id"), journal: movement.GetString("journal_entry"), notes: notes}
		if err := saveStockMovement(txApp, companyID, movement.GetString("item"), layer.Id, date, movementVoidReversal, sourceKind, sourceID, negQty, unit, negValue, movement.Id, details); err != nil {
			return err
		}
		if _, ok := touched[movement.GetString("item")]; !ok {
			item, err := txApp.FindRecordById(CollectionItems, movement.GetString("item"))
			if err != nil || item.GetString("company") != companyID {
				return ErrInventoryConflict
			}
			touched[item.Id] = item
		}
	}
	for _, item := range touched {
		if err := recomputeItemStock(txApp, companyID, item, method); err != nil {
			return err
		}
	}
	return nil
}

func recomputeItemStock(txApp core.App, companyID string, item *core.Record, method string) error {
	var qtyMicros int64
	var avg int64
	var err error
	if method == costingWeightedAverage {
		qtyMicros, avg, err = replayWeightedAverage(txApp, companyID, item.Id)
	} else {
		qtyMicros, avg, err = recomputeFIFOItem(txApp, companyID, item.Id)
	}
	if err != nil {
		return err
	}
	return saveItemStockCache(txApp, item, qtyMicros, avg)
}

func saveItemStockCache(txApp core.App, item *core.Record, qtyMicros, avg int64) error {
	text, err := formatQtyMicros(qtyMicros)
	if err != nil {
		return err
	}
	item.Set("qty_on_hand", text)
	item.Set("avg_cost_cents", avg)
	if err := txApp.Save(item); err != nil {
		return fmt.Errorf("update item stock cache: %w", err)
	}
	return nil
}

func recomputeFIFOItem(txApp core.App, companyID, itemID string) (int64, int64, error) {
	layers, err := loadItemLayers(txApp, companyID, itemID)
	if err != nil {
		return 0, 0, err
	}
	var qty int64
	var num big.Int
	for _, layer := range layers {
		rem, err := parseQtyMicros(blankQty(layer.GetString("qty_remaining")))
		if err != nil || rem <= 0 {
			continue
		}
		unit, err := int64FromRecord(layer, "unit_cost_cents")
		if err != nil {
			return 0, 0, err
		}
		qty += rem
		var layerValue big.Int
		num.Add(&num, layerValue.Mul(big.NewInt(rem), big.NewInt(unit)))
	}
	if qty == 0 {
		return 0, 0, nil
	}
	avg, err := roundDivHalfAway(&num, qty)
	if err != nil {
		return 0, 0, err
	}
	return qty, avg, nil
}

func replayWeightedAverage(txApp core.App, companyID, itemID string) (int64, int64, error) {
	movements, err := stockMovementsThrough(txApp, companyID, itemID, "9999-12-31")
	if err != nil {
		return 0, 0, err
	}
	return weightedAverageFromMovements(movements)
}

func weightedAverageFromMovements(movements []*core.Record) (int64, int64, error) {
	voided := map[string]bool{}
	reversed := map[string]bool{}
	for _, movement := range movements {
		if original := movement.GetString("reversal_of_movement"); original != "" {
			reversed[original] = true
		} else if movement.GetString("movement_type") == movementVoidReversal {
			voided[movement.GetString("source_kind")+":"+movement.GetString("source_id")] = true
		}
	}
	var qty int64
	var avg int64
	for _, movement := range movements {
		key := movement.GetString("source_kind") + ":" + movement.GetString("source_id")
		if reversed[movement.Id] || voided[key] || movement.GetString("movement_type") == movementVoidReversal {
			continue
		}
		delta, err := parseQtyMicros(movement.GetString("qty_change"))
		if err != nil {
			return 0, 0, err
		}
		if delta > 0 {
			value, err := int64FromRecord(movement, "value_cents")
			if err != nil {
				return 0, 0, err
			}
			avg, err = weightedAvgCents(qty, avg, delta, value)
			if err != nil {
				return 0, 0, err
			}
			qty += delta
		} else if delta < 0 {
			qty += delta
			if qty < 0 {
				return 0, 0, fmt.Errorf("%w: weighted-average quantity went negative", ErrInsufficientStock)
			}
		}
	}
	return qty, avg, nil
}

type stockMovementDetails struct {
	line    string
	journal string
	notes   string
}

func attachStockMovementJournal(app core.App, company, kind, source, journal string) error {
	_, err := app.DB().NewQuery(`UPDATE stock_movements
		SET journal_entry = {:journal}
		WHERE company = {:company} AND source_kind = {:kind} AND source_id = {:source}
			AND journal_entry = '' AND movement_type != 'void_reversal'
			AND EXISTS (SELECT 1 FROM journal_entries WHERE id = {:journal} AND company = {:company})`).
		Bind(dbx.Params{"company": company, "kind": kind, "source": source, "journal": journal}).Execute()
	return err
}

func saveStockMovement(txApp core.App, companyID, itemID, layerID, moveDate, movementType, sourceKind, sourceID, qtyText string, unitCost, value int64, reversalOf string, details stockMovementDetails) error {
	seq, err := nextStockSequence(txApp, CollectionStockMovements, companyID, itemID)
	if err != nil {
		return err
	}
	publicID, err := NextSequence(txApp, "stock_movements.public_id")
	if err != nil {
		return err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionStockMovements)
	if err != nil {
		return err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("item", itemID)
	if layerID != "" {
		rec.Set("stock_layer", layerID)
	}
	rec.Set("movement_date", moveDate)
	rec.Set("movement_type", movementType)
	rec.Set("reversal_of_movement", reversalOf)
	rec.Set("source_kind", sourceKind)
	rec.Set("source_id", sourceID)
	rec.Set("source_line_id", details.line)
	rec.Set("journal_entry", details.journal)
	rec.Set("notes", details.notes)
	rec.Set("qty_change", qtyText)
	rec.Set("unit_cost_cents", unitCost)
	rec.Set("value_cents", value)
	rec.Set("sequence_order", seq)
	if err := txApp.Save(rec); err != nil {
		return fmt.Errorf("create stock movement: %w", err)
	}
	return nil
}

func nextStockSequence(txApp core.App, collection, companyID, itemID string) (int64, error) {
	var maxSeq int64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(MAX(sequence_order), 0)
		FROM ` + collection + `
		WHERE company = {:company} AND item = {:item}
	`).Bind(dbx.Params{"company": companyID, "item": itemID}).Row(&maxSeq)
	if err != nil {
		return 0, fmt.Errorf("next %s sequence: %w", collection, err)
	}
	return maxSeq + 1, nil
}

func loadItemLayers(txApp core.App, companyID, itemID string) ([]*core.Record, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionStockLayers,
		"company = {:company} && item = {:item}",
		"sequence_order,public_id",
		0,
		0,
		dbx.Params{"company": companyID, "item": itemID},
	)
	if err != nil {
		return nil, fmt.Errorf("load stock layers: %w", err)
	}
	return recs, nil
}

func inventoryLedgerBalance(txApp core.App, companyID, asOf string) (int64, error) {
	var raw float64
	err := txApp.DB().NewQuery(`
		SELECT COALESCE(SUM(
			CASE
				WHEN account.normal_balance = 'credit' THEN line.credit_cents - line.debit_cents
				ELSE line.debit_cents - line.credit_cents
			END
		), 0)
		FROM ` + CollectionJournalLines + ` AS line
		INNER JOIN ` + CollectionJournalEntries + ` AS entry
			ON entry.id = line.journal_entry AND entry.company = line.company
		INNER JOIN ` + CollectionAccounts + ` AS account
			ON account.id = line.account AND account.company = line.company
		WHERE line.company = {:company}
		  AND account.subtype = 'inventory'
		  AND entry.is_posted = 1
		  AND entry.entry_date <= {:as_of}
	`).Bind(dbx.Params{"company": companyID, "as_of": asOf}).Row(&raw)
	if err != nil {
		return 0, fmt.Errorf("sum inventory ledger balance: %w", err)
	}
	cents, err := CentsFromRecord(raw)
	if err != nil {
		return 0, err
	}
	return int64(cents), nil
}

func companyCostingMethod(company *core.Record) (string, error) {
	method := strings.TrimSpace(company.GetString("inventory_costing_method"))
	switch method {
	case costingFIFO:
		return costingFIFO, nil
	case "", costingWeightedAverage:
		return costingWeightedAverage, nil
	default:
		return "", fmt.Errorf("%w: unknown inventory costing method %q", ErrInvalidInventory, method)
	}
}

func resolveInventoryAssetAccount(txApp core.App, companyID string, item *core.Record) (*core.Record, error) {
	if id := strings.TrimSpace(item.GetString("inventory_asset_account")); id != "" {
		acc, err := txApp.FindRecordById(CollectionAccounts, id)
		if err == nil && acc != nil && acc.GetString("company") == companyID && !accountDeleted(acc) && acc.GetBool("is_active") {
			return acc, nil
		}
	}
	recs, err := txApp.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company} && subtype = 'inventory' && is_active = true && deleted_at = ''",
		"code",
		50,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load inventory accounts: %w", err)
	}
	var system *core.Record
	var any *core.Record
	for _, rec := range recs {
		if any == nil {
			any = rec
		}
		if rec.GetBool("is_system") {
			system = rec
			break
		}
	}
	if system != nil {
		return system, nil
	}
	if any != nil {
		return any, nil
	}
	return nil, fmt.Errorf("%w: no inventory asset account is configured", ErrInvalidInventory)
}

type itemAccountIDs struct {
	income         string
	expense        string
	inventoryAsset string
	cogs           string
}

func resolveCatalogAccounts(txApp core.App, companyID string, norm normalizedItem) (itemAccountIDs, error) {
	var out itemAccountIDs
	var err error
	if out.income, err = optionalItemAccount(txApp, companyID, norm.incomeAccountID, "income account", norm.allowInactiveAccounts); err != nil {
		return out, err
	}
	if out.expense, err = optionalItemAccount(txApp, companyID, norm.expenseAccountID, "expense account", norm.allowInactiveAccounts); err != nil {
		return out, err
	}
	if out.inventoryAsset, err = optionalItemAccount(txApp, companyID, norm.inventoryAssetAccountID, "inventory asset account", norm.allowInactiveAccounts); err != nil {
		return out, err
	}
	if out.cogs, err = optionalItemAccount(txApp, companyID, norm.cogsAccountID, "COGS account", norm.allowInactiveAccounts); err != nil {
		return out, err
	}
	return out, nil
}

func optionalItemAccount(txApp core.App, companyID string, publicID int64, label string, allowInactive bool) (string, error) {
	if publicID == 0 {
		return "", nil
	}
	if publicID < 0 || publicID > MaxSafeCents {
		return "", fmt.Errorf("%w: %s is out of range", ErrInvalidInventory, label)
	}
	acc, err := findCompanyAccount(txApp, companyID, publicID)
	if err != nil {
		return "", err
	}
	if acc == nil || (!allowInactive && !acc.GetBool("is_active")) {
		return "", fmt.Errorf("%w: %s %d was not found", ErrInvalidInventory, label, publicID)
	}
	return acc.Id, nil
}

// resolveItemTaxCodes maps the v1 default tax public ids to records in the
// caller's company. Zero clears the relation. An unknown or foreign id fails
// before any item write so the caller can roll the surrounding transaction
// back.
func resolveItemTaxCodes(txApp core.App, companyID string, norm *normalizedItem) error {
	resolve := func(publicID int64, set bool, label string) (string, error) {
		if !set {
			return "", nil
		}
		if publicID == 0 {
			return "", nil
		}
		if publicID < 0 || publicID > MaxSafeCents {
			return "", fmt.Errorf("%w: %s is out of range", ErrInvalidItemDefaultTaxCode, label)
		}
		rec, err := txApp.FindFirstRecordByFilter(
			CollectionTaxCodes,
			"company = {:company} && public_id = {:public_id}",
			dbx.Params{"company": companyID, "public_id": publicID},
		)
		if err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return "", ErrInvalidItemDefaultTaxCode
			}
			return "", fmt.Errorf("lookup %s %d: %w", label, publicID, err)
		}
		if rec == nil || rec.GetString("company") != companyID {
			return "", ErrInvalidItemDefaultTaxCode
		}
		return rec.Id, nil
	}
	var err error
	if norm.defaultTaxRecordID, err = resolve(norm.defaultTaxPublicID, norm.defaultTaxSet, "default tax code"); err != nil {
		return err
	}
	if norm.defaultSecondaryTaxRecordID, err = resolve(norm.defaultSecondaryTaxPublicID, norm.defaultSecondaryTaxSet, "default secondary tax code"); err != nil {
		return err
	}
	return nil
}

func resolveItemCategory(txApp core.App, companyID string, publicID int64) (string, error) {
	if publicID == 0 {
		return "", nil
	}
	if publicID < 0 || publicID > MaxSafeCents {
		return "", fmt.Errorf("%w: item category is out of range", ErrInvalidInventory)
	}
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionItemCategories,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", fmt.Errorf("%w: item category %d was not found", ErrInvalidInventory, publicID)
		}
		return "", err
	}
	if rec == nil {
		return "", fmt.Errorf("%w: item category %d was not found", ErrInvalidInventory, publicID)
	}
	return rec.Id, nil
}

func normalizeItemInput(input ItemInput) (normalizedItem, error) {
	if input.ID < 0 || input.ID > MaxSafeCents {
		return normalizedItem{}, fmt.Errorf("%w: item id is out of range", ErrInvalidInventory)
	}
	if input.ID == 0 && strings.TrimSpace(input.ExpectedUpdated) != "" {
		return normalizedItem{}, fmt.Errorf("%w: expected_updated must be empty when creating an item", ErrInvalidInventory)
	}
	norm := normalizedItem{
		id:                          input.ID,
		expectedUpdated:             strings.TrimSpace(input.ExpectedUpdated),
		categoryID:                  input.ItemCategoryID,
		sku:                         strings.TrimSpace(input.SKU),
		name:                        strings.TrimSpace(input.Name),
		description:                 strings.TrimSpace(input.Description),
		itemType:                    strings.TrimSpace(input.Type),
		trackInventory:              input.TrackInventory,
		incomeAccountID:             input.IncomeAccountID,
		expenseAccountID:            input.ExpenseAccountID,
		inventoryAssetAccountID:     input.InventoryAssetAccountID,
		cogsAccountID:               input.COGSAccountID,
		defaultPriceCents:           input.DefaultPriceCents,
		reorderPoint:                strings.TrimSpace(input.ReorderPoint),
		active:                      input.Active,
		defaultTaxPublicID:          input.DefaultTaxCodeID,
		defaultSecondaryTaxPublicID: input.DefaultSecondaryTaxCodeID,
		defaultTaxSet:               input.DefaultTaxCodeSet,
		defaultSecondaryTaxSet:      input.DefaultSecondaryTaxCodeSet,
		openingQty:                  strings.TrimSpace(input.OpeningQty),
		openingCostCents:            input.OpeningCostCents,
		allowInactiveAccounts:       input.AllowInactiveAccounts,
	}
	if input.DefaultTaxCodeSet && (input.DefaultTaxCodeID < 0 || input.DefaultTaxCodeID > MaxSafeCents) {
		return normalizedItem{}, ErrInvalidItemDefaultTaxCode
	}
	if input.DefaultSecondaryTaxCodeSet && (input.DefaultSecondaryTaxCodeID < 0 || input.DefaultSecondaryTaxCodeID > MaxSafeCents) {
		return normalizedItem{}, ErrInvalidItemDefaultTaxCode
	}
	if norm.name == "" || utf8.RuneCountInString(norm.name) > 255 || strings.ContainsAny(norm.name, "\r\n\x00") {
		return normalizedItem{}, fmt.Errorf("%w: item name is required and must be 255 characters or fewer", ErrInvalidInventory)
	}
	if !validItemType(norm.itemType) {
		return normalizedItem{}, fmt.Errorf("%w: type must be inventory, non_inventory, service, other_charge, or bundle", ErrInvalidInventory)
	}
	if utf8.RuneCountInString(norm.sku) > 100 || strings.ContainsAny(norm.sku, "\r\n\x00") {
		return normalizedItem{}, fmt.Errorf("%w: sku must be 100 characters or fewer", ErrInvalidInventory)
	}
	if len(norm.description) > maxLongTextBytes || strings.ContainsRune(norm.description, '\x00') {
		return normalizedItem{}, fmt.Errorf("%w: description is too long", ErrInvalidInventory)
	}
	if norm.defaultPriceCents < 0 || norm.defaultPriceCents > MaxSafeCents {
		return normalizedItem{}, fmt.Errorf("%w: default price is out of range", ErrInvalidInventory)
	}
	if norm.reorderPoint != "" {
		micros, err := parseQtyMicros(norm.reorderPoint)
		if err != nil || micros < 0 {
			return normalizedItem{}, fmt.Errorf("%w: reorder point must be a non-negative decimal", ErrInvalidInventory)
		}
		formatted, err := formatQtyMicros(micros)
		if err != nil {
			return normalizedItem{}, err
		}
		norm.reorderPoint = formatted
	}
	if norm.openingQty != "" {
		micros, err := parseQtyMicros(norm.openingQty)
		if err != nil || micros < 0 {
			return normalizedItem{}, fmt.Errorf("%w: opening qty must be a non-negative decimal", ErrInvalidInventory)
		}
		formatted, err := formatQtyMicros(micros)
		if err != nil {
			return normalizedItem{}, err
		}
		norm.openingQty = formatted
	}
	if norm.openingCostCents < 0 || norm.openingCostCents > MaxSafeCents {
		return normalizedItem{}, fmt.Errorf("%w: opening cost is out of range", ErrInvalidInventory)
	}
	if norm.categoryID < 0 || norm.categoryID > MaxSafeCents {
		return normalizedItem{}, fmt.Errorf("%w: item category is out of range", ErrInvalidInventory)
	}
	return norm, nil
}

func validItemType(value string) bool {
	switch value {
	case "inventory", "non_inventory", "service", "other_charge", "bundle":
		return true
	default:
		return false
	}
}

func validStockAdjustmentReason(value string) bool {
	switch value {
	case "opening_balance", "shrinkage", "damage", "recount", "write_off", "other":
		return true
	default:
		return false
	}
}

func stockAdjustmentReasonLabel(reason string) string {
	switch reason {
	case "opening_balance":
		return "Opening balance"
	case "shrinkage":
		return "Shrinkage"
	case "damage":
		return "Damage"
	case "recount":
		return "Recount"
	case "write_off":
		return "Write-off"
	default:
		return "Other"
	}
}

func itemCategoryNameTaken(txApp core.App, companyID, name string) (bool, error) {
	var count int
	err := txApp.DB().NewQuery(`
		SELECT COUNT(*) FROM ` + CollectionItemCategories + `
		WHERE company = {:company} AND LOWER(name) = LOWER({:name})
	`).Bind(dbx.Params{"company": companyID, "name": name}).Row(&count)
	if err != nil {
		return false, fmt.Errorf("check item category name: %w", err)
	}
	return count > 0, nil
}

func findCompanyItem(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 {
		return nil, nil
	}
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionItems,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup item %d: %w", publicID, err)
	}
	return rec, nil
}

func findCompanyAdjustment(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionStockAdjustments,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup stock adjustment %d: %w", publicID, err)
	}
	return rec, nil
}

func loadAdjustmentLineRecords(txApp core.App, companyID, adjustmentID string) ([]*core.Record, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionStockAdjustmentLines,
		"company = {:company} && stock_adjustment = {:adjustment}",
		"line_order,public_id",
		maxInventoryLines,
		0,
		dbx.Params{"company": companyID, "adjustment": adjustmentID},
	)
	if err != nil {
		return nil, fmt.Errorf("load stock adjustment lines: %w", err)
	}
	return recs, nil
}

func applyItemMutation(rec *core.Record, norm normalizedItem, categoryRecID string, accounts itemAccountIDs) {
	rec.Set("item_category", categoryRecID)
	rec.Set("sku", norm.sku)
	rec.Set("name", norm.name)
	rec.Set("description", norm.description)
	rec.Set("type", norm.itemType)
	rec.Set("track_inventory", norm.trackInventory)
	rec.Set("income_account", accounts.income)
	rec.Set("expense_account", accounts.expense)
	rec.Set("inventory_asset_account", accounts.inventoryAsset)
	rec.Set("cogs_account", accounts.cogs)
	rec.Set("default_price_cents", norm.defaultPriceCents)
	rec.Set("reorder_point", norm.reorderPoint)
	rec.Set("is_active", norm.active)
	if norm.defaultTaxSet {
		rec.Set("default_tax_code", norm.defaultTaxRecordID)
	}
	if norm.defaultSecondaryTaxSet {
		rec.Set("default_secondary_tax_code", norm.defaultSecondaryTaxRecordID)
	}
}

func itemInputMatches(rec *core.Record, norm normalizedItem, categoryRecID string, accounts itemAccountIDs) bool {
	price, _ := int64FromRecord(rec, "default_price_cents")
	if norm.defaultTaxSet && rec.GetString("default_tax_code") != norm.defaultTaxRecordID {
		return false
	}
	if norm.defaultSecondaryTaxSet && rec.GetString("default_secondary_tax_code") != norm.defaultSecondaryTaxRecordID {
		return false
	}
	return rec.GetString("item_category") == categoryRecID &&
		rec.GetString("sku") == norm.sku &&
		rec.GetString("name") == norm.name &&
		rec.GetString("description") == norm.description &&
		rec.GetString("type") == norm.itemType &&
		rec.GetBool("track_inventory") == norm.trackInventory &&
		rec.GetString("income_account") == accounts.income &&
		rec.GetString("expense_account") == accounts.expense &&
		rec.GetString("inventory_asset_account") == accounts.inventoryAsset &&
		rec.GetString("cogs_account") == accounts.cogs &&
		price == norm.defaultPriceCents &&
		strings.TrimSpace(rec.GetString("reorder_point")) == norm.reorderPoint &&
		rec.GetBool("is_active") == norm.active
}

func itemCategoryResult(rec *core.Record) ItemCategoryResult {
	publicID, _ := int64FromRecord(rec, "public_id")
	return ItemCategoryResult{
		ID:       publicID,
		IsActive: rec.GetBool("is_active"),
		Name:     rec.GetString("name"),
		Created:  rec.GetDateTime("created").String(),
		Updated:  rec.GetDateTime("updated").String(),
	}
}

func itemResult(txApp core.App, rec *core.Record) (ItemResult, error) {
	publicID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return ItemResult{}, err
	}
	price, _ := int64FromRecord(rec, "default_price_cents")
	avg, _ := int64FromRecord(rec, "avg_cost_cents")
	qty := strings.TrimSpace(rec.GetString("qty_on_hand"))
	if qty == "" {
		qty = "0"
	}
	categoryID, err := relationPublicID(txApp, CollectionItemCategories, rec.GetString("item_category"))
	if err != nil {
		return ItemResult{}, err
	}
	incomeID, err := relationPublicID(txApp, CollectionAccounts, rec.GetString("income_account"))
	if err != nil {
		return ItemResult{}, err
	}
	expenseID, err := relationPublicID(txApp, CollectionAccounts, rec.GetString("expense_account"))
	if err != nil {
		return ItemResult{}, err
	}
	assetID, err := relationPublicID(txApp, CollectionAccounts, rec.GetString("inventory_asset_account"))
	if err != nil {
		return ItemResult{}, err
	}
	cogsID, err := relationPublicID(txApp, CollectionAccounts, rec.GetString("cogs_account"))
	if err != nil {
		return ItemResult{}, err
	}
	var components []ItemComponent
	if rec.GetString("type") == "bundle" {
		components, err = LoadItemComponents(txApp, rec.GetString("company"), rec.Id)
		if err != nil {
			return ItemResult{}, err
		}
	}
	return ItemResult{
		Components:              components,
		ID:                      publicID,
		ItemCategoryID:          categoryID,
		SKU:                     rec.GetString("sku"),
		Name:                    rec.GetString("name"),
		Description:             rec.GetString("description"),
		Type:                    rec.GetString("type"),
		TrackInventory:          rec.GetBool("track_inventory"),
		IncomeAccountID:         incomeID,
		ExpenseAccountID:        expenseID,
		InventoryAssetAccountID: assetID,
		COGSAccountID:           cogsID,
		DefaultPriceCents:       price,
		ReorderPoint:            rec.GetString("reorder_point"),
		QtyOnHand:               qty,
		AvgCostCents:            avg,
		Active:                  rec.GetBool("is_active"),
		Created:                 rec.GetDateTime("created").String(),
		Updated:                 rec.GetDateTime("updated").String(),
	}, nil
}

func loadStockAdjustmentResult(txApp core.App, companyID string, rec *core.Record) (StockAdjustmentResult, error) {
	publicID, err := int64FromRecord(rec, "public_id")
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	journalID, err := relationPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry"))
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	lineRecs, err := loadAdjustmentLineRecords(txApp, companyID, rec.Id)
	if err != nil {
		return StockAdjustmentResult{}, err
	}
	lines := make([]StockAdjustmentLineResult, 0, len(lineRecs))
	for _, line := range lineRecs {
		lineID, err := int64FromRecord(line, "public_id")
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		itemID, err := relationPublicID(txApp, CollectionItems, line.GetString("item"))
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		unit, _ := int64FromRecord(line, "unit_cost_cents")
		value, _ := int64FromRecord(line, "value_cents")
		order, _ := int64FromRecord(line, "line_order")
		class, err := adjustmentDimensionPublicID(txApp, CollectionClassifications, companyID, line.GetString("class"))
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		location, err := adjustmentDimensionPublicID(txApp, CollectionLocations, companyID, line.GetString("location"))
		if err != nil {
			return StockAdjustmentResult{}, err
		}
		lines = append(lines, StockAdjustmentLineResult{
			ClassID:       class,
			LocationID:    location,
			ID:            lineID,
			ItemID:        itemID,
			QtyChange:     line.GetString("qty_change"),
			UnitCostCents: unit,
			ValueCents:    value,
			LineOrder:     int(order),
			Notes:         line.GetString("notes"),
		})
	}
	status := strings.TrimSpace(rec.GetString("status"))
	if status == "" {
		status = "draft"
	}
	return StockAdjustmentResult{
		ID:             publicID,
		AdjustmentNo:   rec.GetString("adjustment_no"),
		AdjustmentDate: rec.GetString("adjustment_date"),
		Reason:         rec.GetString("reason"),
		Notes:          rec.GetString("notes"),
		Status:         status,
		JournalEntryID: journalID,
		PostedAt:       dateTimeText(rec, "posted_at"),
		VoidedAt:       dateTimeText(rec, "voided_at"),
		Lines:          lines,
		Created:        rec.GetDateTime("created").String(),
		Updated:        rec.GetDateTime("updated").String(),
	}, nil
}

func adjustmentDimensionPublicID(app core.App, collection, company, id string) (int64, error) {
	if id == "" {
		return 0, nil
	}
	rec, err := app.FindFirstRecordByFilter(collection, "company = {:company} && id = {:id}",
		dbx.Params{"company": company, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return rec.GetInt64("public_id"), nil
}

func relationPublicID(txApp core.App, collection, recordID string) (int64, error) {
	recordID = strings.TrimSpace(recordID)
	if recordID == "" {
		return 0, nil
	}
	rec, err := txApp.FindRecordById(collection, recordID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return int64FromRecord(rec, "public_id")
}

func dateTimeText(rec *core.Record, field string) string {
	stamp := rec.GetDateTime(field)
	if stamp.IsZero() {
		return ""
	}
	return stamp.String()
}

func itemDeleted(rec *core.Record) bool {
	return rec == nil || !rec.GetDateTime("deleted_at").IsZero()
}

func blankQty(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "0"
	}
	return raw
}

func parseQtyMicros(raw string) (int64, error) {
	raw = strings.TrimSpace(raw)
	if !inventoryQtyPattern.MatchString(raw) {
		return 0, fmt.Errorf("%w: %w", ErrInvalidInventory, ErrInvalidDecimal)
	}
	neg := strings.HasPrefix(raw, "-")
	body := raw
	if neg {
		body = raw[1:]
	}
	wholeText, fracText, _ := strings.Cut(body, ".")
	for len(fracText) < 4 {
		fracText += "0"
	}
	whole, err := strconv.ParseInt(wholeText, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: quantity is out of range", ErrInvalidInventory)
	}
	frac, err := strconv.ParseInt(fracText, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: quantity is out of range", ErrInvalidInventory)
	}
	micros := whole*inventoryQtyScale + frac
	if neg {
		micros = -micros
	}
	return micros, nil
}

func formatQtyMicros(micros int64) (string, error) {
	if micros > 9999999999999999 || micros < -9999999999999999 {
		return "", fmt.Errorf("%w: quantity is out of range", ErrInvalidInventory)
	}
	neg := micros < 0
	if neg {
		micros = -micros
	}
	whole := micros / inventoryQtyScale
	frac := micros % inventoryQtyScale
	body := strconv.FormatInt(whole, 10)
	if frac != 0 {
		fracText := fmt.Sprintf("%04d", frac)
		fracText = strings.TrimRight(fracText, "0")
		body += "." + fracText
	}
	if neg {
		body = "-" + body
	}
	return body, nil
}

func qtyValueCents(qtyMicros, unitCost int64) (int64, error) {
	if unitCost < 0 {
		return 0, fmt.Errorf("%w: unit cost", ErrInvalidInventory)
	}
	num := new(big.Int).Mul(big.NewInt(qtyMicros), big.NewInt(unitCost))
	return roundDivHalfAway(num, inventoryQtyScale)
}

func weightedAvgCents(oldQtyMicros, oldAvg, addQtyMicros, addValue int64) (int64, error) {
	newQty := oldQtyMicros + addQtyMicros
	if newQty <= 0 {
		return 0, nil
	}
	num := new(big.Int).Mul(big.NewInt(oldQtyMicros), big.NewInt(oldAvg))
	num.Add(num, new(big.Int).Mul(big.NewInt(addValue), big.NewInt(inventoryQtyScale)))
	return roundDivHalfAway(num, newQty)
}

func roundDivHalfAway(numerator *big.Int, denominator int64) (int64, error) {
	if denominator <= 0 {
		return 0, ErrDivisionByZero
	}
	den := big.NewInt(denominator)
	var quo, rem big.Int
	quo.QuoRem(numerator, den, &rem)
	if rem.Sign() != 0 {
		rem.Abs(&rem)
		rem.Lsh(&rem, 1)
		if rem.Cmp(den) >= 0 {
			if numerator.Sign() >= 0 {
				quo.Add(&quo, big.NewInt(1))
			} else {
				quo.Sub(&quo, big.NewInt(1))
			}
		}
	}
	if !quo.IsInt64() {
		return 0, ErrAmountRange
	}
	cents, err := NewCents(quo.Int64())
	if err != nil {
		return 0, err
	}
	return int64(cents), nil
}

func addSafe(a, b int64) (int64, error) {
	sum, err := Cents(a).Add(Cents(b))
	if err != nil {
		return 0, err
	}
	return int64(sum), nil
}

type inventoryPairKey struct {
	asset    string
	offset   string
	class    string
	location string
}

func sortPairKeys(keys []inventoryPairKey) {
	slices.SortFunc(keys, func(a, b inventoryPairKey) int {
		return cmp.Or(cmp.Compare(a.asset, b.asset), cmp.Compare(a.offset, b.offset),
			cmp.Compare(a.class, b.class), cmp.Compare(a.location, b.location))
	})
}
