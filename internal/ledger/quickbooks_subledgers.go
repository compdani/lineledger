package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"

	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	quickBooksSubledgerPreviewLimit = 200

	quickBooksContactSeqScope       = "contacts.public_id"
	quickBooksItemCategorySeqScope  = "item_categories.public_id"
	quickBooksItemSeqScope          = "items.public_id"
	quickBooksInvoiceSeqScope       = "invoices.public_id"
	quickBooksInvoiceLineSeqScope   = "invoice_lines.public_id"
	quickBooksBillSeqScope          = "bills.public_id"
	quickBooksBillLineSeqScope      = "bill_lines.public_id"
	quickBooksStockAdjSeqScope      = "stock_adjustments.public_id"
	quickBooksStockAdjLineSeqScope  = "stock_adjustment_lines.public_id"
	quickBooksAssetCategorySeqScope = "asset_categories.public_id"
	quickBooksAssetSeqScope         = "assets.public_id"

	msgMissingOpeningBalanceEquity         = "Missing 'Opening Balance Equity' account."
	msgMissingOpeningBalanceEquityInvoices = "Missing 'Opening Balance Equity' account — chart of accounts must include an Equity account named 'Opening Balance Equity'."
	msgMissingSystemAR                     = "Missing system Accounts Receivable account."
	msgMissingSystemAP                     = "Missing system Accounts Payable account."
	msgMissingInventoryAsset               = "Missing Inventory Asset account."

	openingDocumentMemo   = "Opening balance — carried over from QuickBooks"
	openingInventoryNotes = "Opening inventory balance — carried over from QuickBooks"
	openingFixedAssetMemo = "Opening fixed asset register — carried over from QuickBooks"

	validItemTypes = "inventory, non_inventory, service, other_charge, bundle"
)

var positiveQtyPattern = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,11})(?:\.[0-9]{1,4})?$`)

// quickBooksImportAbort rolls the surrounding transaction back and is reported
// as a row-0 "Import aborted" diagnostic instead of a transport error.
type quickBooksImportAbort struct {
	reason string
}

func (e *quickBooksImportAbort) Error() string {
	if e == nil {
		return "import aborted"
	}
	return e.reason
}

// QuickBooksContactsPreviewRow matches AbstractContactImporter preview rows.
type QuickBooksContactsPreviewRow struct {
	Row         int    `json:"row"`
	DisplayName string `json:"display_name"`
	Email       string `json:"email"`
	Action      string `json:"action"`
}

// QuickBooksContactsSummary matches AbstractContactImporter summary counts.
type QuickBooksContactsSummary struct {
	Rows    int `json:"rows"`
	Created int `json:"created"`
	Merged  int `json:"merged"`
}

// QuickBooksContactsResult is the outcome of PreviewQuickBooksContacts or
// CommitQuickBooksContacts. CreatedIDs carries public contact ids.
type QuickBooksContactsResult struct {
	DryRun      bool                           `json:"is_dry_run"`
	PreviewRows []QuickBooksContactsPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic        `json:"errors"`
	CreatedIDs  []int64                        `json:"created_ids"`
	Summary     QuickBooksContactsSummary      `json:"summary"`
}

// OK reports whether the preview or commit recorded no diagnostics.
func (r QuickBooksContactsResult) OK() bool { return len(r.Errors) == 0 }

// QuickBooksItemsPreviewRow matches ItemsImporter preview rows.
type QuickBooksItemsPreviewRow struct {
	Row    int    `json:"row"`
	SKU    string `json:"sku"`
	Name   string `json:"name"`
	Action string `json:"action"`
}

// QuickBooksItemsSummary matches ItemsImporter summary counts.
type QuickBooksItemsSummary struct {
	Rows            int `json:"rows"`
	Created         int `json:"created"`
	SkippedExisting int `json:"skipped_existing"`
}

// QuickBooksItemsResult is the outcome of PreviewQuickBooksItems or
// CommitQuickBooksItems.
type QuickBooksItemsResult struct {
	DryRun      bool                        `json:"is_dry_run"`
	PreviewRows []QuickBooksItemsPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic     `json:"errors"`
	CreatedIDs  []int64                     `json:"created_ids"`
	Summary     QuickBooksItemsSummary      `json:"summary"`
}

// OK reports whether the preview or commit recorded no diagnostics.
func (r QuickBooksItemsResult) OK() bool { return len(r.Errors) == 0 }

// QuickBooksOpenInvoicesPreviewRow matches OpenInvoicesImporter preview rows.
type QuickBooksOpenInvoicesPreviewRow struct {
	Row         int    `json:"row"`
	Customer    string `json:"customer"`
	InvoiceNo   string `json:"invoice_no"`
	InvoiceDate string `json:"invoice_date"`
	Balance     string `json:"balance"`
}

// QuickBooksOpenInvoicesSummary matches OpenInvoicesImporter summary counts.
type QuickBooksOpenInvoicesSummary struct {
	Rows         int   `json:"rows"`
	Created      int   `json:"created"`
	TotalARCents int64 `json:"total_ar_cents"`
}

// QuickBooksOpenInvoicesResult is the outcome of PreviewQuickBooksOpenInvoices
// or CommitQuickBooksOpenInvoices.
type QuickBooksOpenInvoicesResult struct {
	DryRun      bool                               `json:"is_dry_run"`
	PreviewRows []QuickBooksOpenInvoicesPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic            `json:"errors"`
	CreatedIDs  []int64                            `json:"created_ids"`
	Summary     QuickBooksOpenInvoicesSummary      `json:"summary"`
}

// OK reports whether the preview or commit recorded no diagnostics.
func (r QuickBooksOpenInvoicesResult) OK() bool { return len(r.Errors) == 0 }

// QuickBooksOpenBillsPreviewRow matches OpenBillsImporter preview rows.
type QuickBooksOpenBillsPreviewRow struct {
	Row      int    `json:"row"`
	Vendor   string `json:"vendor"`
	BillNo   string `json:"bill_no"`
	BillDate string `json:"bill_date"`
	Balance  string `json:"balance"`
}

// QuickBooksOpenBillsSummary matches OpenBillsImporter summary counts.
type QuickBooksOpenBillsSummary struct {
	Rows         int   `json:"rows"`
	Created      int   `json:"created"`
	TotalAPCents int64 `json:"total_ap_cents"`
}

// QuickBooksOpenBillsResult is the outcome of PreviewQuickBooksOpenBills or
// CommitQuickBooksOpenBills.
type QuickBooksOpenBillsResult struct {
	DryRun      bool                            `json:"is_dry_run"`
	PreviewRows []QuickBooksOpenBillsPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic         `json:"errors"`
	CreatedIDs  []int64                         `json:"created_ids"`
	Summary     QuickBooksOpenBillsSummary      `json:"summary"`
}

// OK reports whether the preview or commit recorded no diagnostics.
func (r QuickBooksOpenBillsResult) OK() bool { return len(r.Errors) == 0 }

// QuickBooksInventoryOpeningPreviewRow matches InventoryOpeningBalanceImporter
// preview rows.
type QuickBooksInventoryOpeningPreviewRow struct {
	Row      int    `json:"row"`
	SKU      string `json:"sku"`
	Item     string `json:"item"`
	Qty      string `json:"qty"`
	UnitCost string `json:"unit_cost"`
	Value    string `json:"value"`
}

// QuickBooksInventoryOpeningSummary matches InventoryOpeningBalanceImporter
// summary counts.
type QuickBooksInventoryOpeningSummary struct {
	Rows            int   `json:"rows"`
	Accepted        int   `json:"accepted"`
	TotalValueCents int64 `json:"total_value_cents"`
}

// QuickBooksInventoryOpeningResult is the outcome of
// PreviewQuickBooksInventoryOpening or CommitQuickBooksInventoryOpening.
type QuickBooksInventoryOpeningResult struct {
	DryRun      bool                                   `json:"is_dry_run"`
	PreviewRows []QuickBooksInventoryOpeningPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic                `json:"errors"`
	CreatedIDs  []int64                                `json:"created_ids"`
	Summary     QuickBooksInventoryOpeningSummary      `json:"summary"`
}

// OK reports whether the preview or commit recorded no diagnostics.
func (r QuickBooksInventoryOpeningResult) OK() bool { return len(r.Errors) == 0 }

// QuickBooksFixedAssetsPreviewRow matches FixedAssetsImporter preview rows.
type QuickBooksFixedAssetsPreviewRow struct {
	Row                     int    `json:"row"`
	AssetNo                 string `json:"asset_no"`
	Name                    string `json:"name"`
	Cost                    string `json:"cost"`
	AccumulatedDepreciation string `json:"accumulated_depreciation"`
	NetBookValue            string `json:"net_book_value"`
}

// QuickBooksFixedAssetsSummary matches FixedAssetsImporter summary counts.
type QuickBooksFixedAssetsSummary struct {
	Rows                              int   `json:"rows"`
	Accepted                          int   `json:"accepted"`
	TotalCostCents                    int64 `json:"total_cost_cents"`
	TotalAccumulatedDepreciationCents int64 `json:"total_accumulated_depreciation_cents"`
}

// QuickBooksFixedAssetsResult is the outcome of PreviewQuickBooksFixedAssets
// or CommitQuickBooksFixedAssets.
type QuickBooksFixedAssetsResult struct {
	DryRun      bool                              `json:"is_dry_run"`
	PreviewRows []QuickBooksFixedAssetsPreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic           `json:"errors"`
	CreatedIDs  []int64                           `json:"created_ids"`
	Summary     QuickBooksFixedAssetsSummary      `json:"summary"`
}

// OK reports whether the preview or commit recorded no diagnostics.
func (r QuickBooksFixedAssetsResult) OK() bool { return len(r.Errors) == 0 }

type qbJournalLine struct {
	account *core.Record
	debit   int64
	credit  int64
	memo    string
	contact string
}

type accountBook struct {
	byCode map[string]*core.Record
	byID   map[string]*core.Record
}

func newAccountBook(records []*core.Record) *accountBook {
	book := &accountBook{
		byCode: make(map[string]*core.Record, len(records)),
		byID:   make(map[string]*core.Record, len(records)),
	}
	for _, rec := range records {
		if rec == nil {
			continue
		}
		book.byID[rec.Id] = rec
		if code := rec.GetString("code"); code != "" {
			book.byCode[code] = rec
		}
	}
	return book
}

func (b *accountBook) openingBalanceEquity() *core.Record {
	if b == nil {
		return nil
	}
	var found *core.Record
	for _, rec := range b.byID {
		name := rec.GetString("name")
		if rec.GetString("subtype") != "equity" {
			continue
		}
		if name != openingBalanceEquityName && name != openingBalanceNetAssetsName && name != openingBalEquityName {
			continue
		}
		if found == nil || rec.GetString("code") < found.GetString("code") {
			found = rec
		}
	}
	return found
}

func (b *accountBook) systemBySubtype(subtype string) *core.Record {
	if b == nil {
		return nil
	}
	var found *core.Record
	for _, rec := range b.byID {
		if rec.GetString("subtype") != subtype || !rec.GetBool("is_system") {
			continue
		}
		if found == nil || rec.GetString("code") < found.GetString("code") {
			found = rec
		}
	}
	return found
}

// employeeReimbursementsPayable mirrors Laravel Account::scopeEmployeeReimbursementsPayable:
// is_system = true, subtype = 'current_liability', name = 'Employee Reimbursements Payable'.
func (b *accountBook) employeeReimbursementsPayable() *core.Record {
	if b == nil {
		return nil
	}
	var found *core.Record
	for _, rec := range b.byID {
		if !rec.GetBool("is_system") ||
			rec.GetString("subtype") != "current_liability" ||
			rec.GetString("name") != "Employee Reimbursements Payable" {
			continue
		}
		if found == nil || rec.GetString("code") < found.GetString("code") {
			found = rec
		}
	}
	return found
}

func (b *accountBook) inventoryAsset() *core.Record {
	if rec := b.systemBySubtype(string(quickbooks.SubtypeInventory)); rec != nil {
		return rec
	}
	if b == nil {
		return nil
	}
	var found *core.Record
	for _, rec := range b.byID {
		if rec.GetString("subtype") != string(quickbooks.SubtypeInventory) {
			continue
		}
		if found == nil || rec.GetString("code") < found.GetString("code") {
			found = rec
		}
	}
	return found
}

func loadAccountBook(ctx context.Context, txApp core.App, companyID string) (*accountBook, error) {
	records, err := txApp.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company} && deleted_at = ''",
		"code",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load company accounts: %w", err)
	}
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return newAccountBook(records), nil
}

func (s *Service) runQuickBooksSubledger(ctx context.Context, label string, fn func(txApp core.App) error) error {
	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		txErr := s.app.RunInTransaction(fn)
		if txErr == nil {
			return nil
		}
		var abort *quickBooksImportAbort
		if errors.As(txErr, &abort) {
			return txErr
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
	return fmt.Errorf("quickbooks %s import exhausted retries: %w", label, lastErr)
}

func emptySubledgerIDs() []int64 { return make([]int64, 0) }

func finishSubledgerAbort[T any](result T, err error, clear func(*T)) (T, error) {
	var abort *quickBooksImportAbort
	if errors.As(err, &abort) {
		clear(&result)
		return result, nil
	}
	if err != nil {
		var zero T
		return zero, err
	}
	return result, nil
}

func documentConflict(err error, field string) error {
	if err == nil {
		return nil
	}
	if isUniqueConstraintError(err) && strings.Contains(strings.ToLower(err.Error()), strings.ToLower(field)) {
		return &quickBooksImportAbort{reason: err.Error()}
	}
	if isUniqueConstraintError(err) {
		return fmt.Errorf("%w: %v", errRetryableTxRace, err)
	}
	return err
}

func subledgerRowNum(explicit, index int) int {
	if explicit > 0 {
		return explicit
	}
	return index + 2
}

func requireService(s *Service, ctx context.Context) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	if ctx != nil {
		return ctx.Err()
	}
	return nil
}

func parseConversionDate(raw string) (DateOnly, error) {
	parsed, err := ParseDateOnly(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("%w: invalid conversion date %q", ErrInvalidCommand, raw)
	}
	return parsed, nil
}

func boundedRowCount(n int) error {
	if n > QuickBooksChartMaxRows {
		return fmt.Errorf("%w: import exceeds maximum of %d rows", ErrInvalidCommand, QuickBooksChartMaxRows)
	}
	return nil
}

// PreviewQuickBooksContacts evaluates a customer or vendor file against the
// company's contacts without writing records. Live authorization is rechecked
// inside the snapshot transaction.
func (s *Service) PreviewQuickBooksContacts(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	file quickbooks.ContactsFile,
) (QuickBooksContactsResult, error) {
	return s.runQuickBooksContacts(ctx, actor, companyID, file, false)
}

// CommitQuickBooksContacts creates or merges contacts from file. An existing
// non-deleted contact with the same display_name gains the file's customer or
// vendor role. New contacts allocate contacts.public_id.
func (s *Service) CommitQuickBooksContacts(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	file quickbooks.ContactsFile,
) (QuickBooksContactsResult, error) {
	return s.runQuickBooksContacts(ctx, actor, companyID, file, true)
}

func (s *Service) runQuickBooksContacts(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	file quickbooks.ContactsFile,
	commit bool,
) (QuickBooksContactsResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksContactsResult{}, err
	}
	switch file.Role {
	case quickbooks.ContactRoleCustomer, quickbooks.ContactRoleVendor:
	default:
		return QuickBooksContactsResult{}, fmt.Errorf("%w: contact role must be customer or vendor", ErrInvalidCommand)
	}
	if err := boundedRowCount(len(file.Rows)); err != nil {
		return QuickBooksContactsResult{}, err
	}

	var result QuickBooksContactsResult
	err := s.runQuickBooksSubledger(ctx, "contacts", func(txApp core.App) error {
		var runErr error
		result, runErr = s.quickBooksContactsInTx(ctx, txApp, actor, companyID, file, commit)
		return runErr
	})
	return finishSubledgerAbort(result, err, func(res *QuickBooksContactsResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Summary.Created = 0
		res.Summary.Merged = 0
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}

func (s *Service) quickBooksContactsInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	file quickbooks.ContactsFile,
	commit bool,
) (QuickBooksContactsResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(accountWriteAuthOptions))
	if err != nil {
		return QuickBooksContactsResult{}, err
	}
	res := QuickBooksContactsResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksContactsPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  emptySubledgerIDs(),
		Summary:     QuickBooksContactsSummary{Rows: len(file.Rows)},
	}
	for i, row := range file.Rows {
		if ctx != nil && ctx.Err() != nil {
			return QuickBooksContactsResult{}, ctx.Err()
		}
		rowNum := subledgerRowNum(row.Row, i)
		name := strings.TrimSpace(row.DisplayName)
		if name == "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "display_name is required."})
			continue
		}
		existing, err := findContactByDisplayName(txApp, companyID, name)
		if err != nil {
			return QuickBooksContactsResult{}, err
		}
		action := QuickBooksChartActionCreate
		if existing != nil {
			action = "merge"
		}
		if len(res.PreviewRows) < quickBooksSubledgerPreviewLimit {
			res.PreviewRows = append(res.PreviewRows, QuickBooksContactsPreviewRow{
				Row:         rowNum,
				DisplayName: name,
				Email:       row.Email,
				Action:      action,
			})
		}
		if !commit {
			continue
		}
		if existing != nil {
			if file.Role == quickbooks.ContactRoleCustomer {
				existing.Set("is_customer", true)
			} else {
				existing.Set("is_vendor", true)
			}
			if err := saveObservedDraft(txApp, tenant, existing, "contact"); err != nil {
				return res, fmt.Errorf("merge contact %q: %w", name, err)
			}
			pubID, err := int64FromRecord(existing, "public_id")
			if err != nil {
				return QuickBooksContactsResult{}, err
			}
			res.Summary.Merged++
			res.CreatedIDs = append(res.CreatedIDs, pubID)
			continue
		}
		pubID, err := NextSequence(txApp, quickBooksContactSeqScope)
		if err != nil {
			return QuickBooksContactsResult{}, err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionContacts)
		if err != nil {
			return QuickBooksContactsResult{}, fmt.Errorf("load contacts collection: %w", err)
		}
		rec := core.NewRecord(col)
		fillContactRecord(rec, companyID, pubID, row, file.Role)
		rec.Set("display_name", name)
		if err := saveObservedDraft(txApp, tenant, rec, "contact"); err != nil {
			return res, fmt.Errorf("create contact %q: %w", name, err)
		}
		res.Summary.Created++
		res.CreatedIDs = append(res.CreatedIDs, pubID)
	}
	return res, nil
}

func fillContactRecord(rec *core.Record, companyID string, publicID int64, row quickbooks.ContactRow, role quickbooks.ContactRole) {
	rec.Set("public_id", publicID)
	rec.Set("company", companyID)
	rec.Set("display_name", strings.TrimSpace(row.DisplayName))
	rec.Set("company_name", row.CompanyName)
	rec.Set("first_name", row.FirstName)
	rec.Set("last_name", row.LastName)
	rec.Set("email", row.Email)
	rec.Set("phone", row.Phone)
	rec.Set("tax_number", row.TaxNumber)
	rec.Set("is_customer", role == quickbooks.ContactRoleCustomer)
	rec.Set("is_vendor", role == quickbooks.ContactRoleVendor)
	rec.Set("is_employee", false)
	rec.Set("billing_line1", row.BillingLine1)
	rec.Set("billing_line2", row.BillingLine2)
	rec.Set("billing_city", row.BillingCity)
	rec.Set("billing_region", row.BillingRegion)
	rec.Set("billing_postal_code", row.BillingPostalCode)
	rec.Set("billing_country", row.BillingCountry)
	rec.Set("shipping_line1", row.ShippingLine1)
	rec.Set("shipping_line2", row.ShippingLine2)
	rec.Set("shipping_city", row.ShippingCity)
	rec.Set("shipping_region", row.ShippingRegion)
	rec.Set("shipping_postal_code", row.ShippingPostalCode)
	rec.Set("shipping_country", row.ShippingCountry)
	rec.Set("notes", row.Notes)
	rec.Set("is_active", row.IsActive)
}

func findContactByDisplayName(txApp core.App, companyID, name string) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionContacts,
		"company = {:company} && display_name = {:name} && deleted_at = ''",
		dbx.Params{"company": companyID, "name": name},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup contact %q: %w", name, err)
	}
	return rec, nil
}

// findContactByRecordID loads a contact a backup import already linked. It
// must still be live in the company and hold the role the document needs.
func findContactByRecordID(txApp core.App, companyID, recordID string, customer bool) (*core.Record, error) {
	filter := "id = {:id} && company = {:company} && deleted_at = '' && is_vendor = true"
	if customer {
		filter = "id = {:id} && company = {:company} && deleted_at = '' && is_customer = true"
	}
	rec, err := txApp.FindFirstRecordByFilter(CollectionContacts, filter, dbx.Params{"id": recordID, "company": companyID})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("lookup contact %q: %w", recordID, err)
	}
	return rec, nil
}

func findContactByRole(txApp core.App, companyID, name string, customer bool) (*core.Record, error) {
	filter := "company = {:company} && display_name = {:name} && deleted_at = '' && is_vendor = true"
	if customer {
		filter = "company = {:company} && display_name = {:name} && deleted_at = '' && is_customer = true"
	}
	recs, err := txApp.FindRecordsByFilter(
		CollectionContacts,
		filter,
		"public_id",
		1,
		0,
		dbx.Params{"company": companyID, "name": name},
	)
	if err != nil {
		return nil, fmt.Errorf("lookup contact %q: %w", name, err)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	return recs[0], nil
}

// PreviewQuickBooksItems evaluates an items file without writing items,
// categories, or sequences.
func (s *Service) PreviewQuickBooksItems(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	file quickbooks.ItemsFile,
) (QuickBooksItemsResult, error) {
	return s.runQuickBooksItems(ctx, actor, companyID, file, false, false)
}

// CommitQuickBooksItems creates items, skipping existing and in-file duplicate
// SKUs, and auto-creates item categories by case-insensitive name.
func (s *Service) CommitQuickBooksItems(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	file quickbooks.ItemsFile,
) (QuickBooksItemsResult, error) {
	return s.runQuickBooksItems(ctx, actor, companyID, file, true, false)
}

func (s *Service) runQuickBooksItems(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	file quickbooks.ItemsFile,
	commit, settingsList bool,
) (QuickBooksItemsResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksItemsResult{}, err
	}
	if err := boundedRowCount(len(file.Rows)); err != nil {
		return QuickBooksItemsResult{}, err
	}
	var result QuickBooksItemsResult
	err := s.runQuickBooksSubledger(ctx, "items", func(txApp core.App) error {
		var runErr error
		if settingsList && commit {
			result, runErr = s.quickBooksItemsInTx(ctx, txApp, actor, companyID, file, false, true)
			if runErr != nil || !result.OK() {
				return runErr
			}
		}
		result, runErr = s.quickBooksItemsInTx(ctx, txApp, actor, companyID, file, commit, settingsList)
		return runErr
	})
	return finishSubledgerAbort(result, err, func(res *QuickBooksItemsResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Summary.Created = 0
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}

func (s *Service) quickBooksItemsInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	file quickbooks.ItemsFile,
	commit, settingsList bool,
) (QuickBooksItemsResult, error) {
	authOptions := quickBooksImportAuthorization(accountWriteAuthOptions)
	if settingsList {
		authOptions = listImportAuthOptions
	}
	_, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, authOptions)
	if err != nil {
		return QuickBooksItemsResult{}, err
	}
	accounts, err := loadCompanyActiveAccountsByCode(ctx, txApp, companyID)
	if err != nil {
		return QuickBooksItemsResult{}, err
	}
	seenSKU, err := loadItemSKUs(txApp, companyID, settingsList)
	if err != nil {
		return QuickBooksItemsResult{}, err
	}
	categories, err := loadItemCategories(txApp, companyID)
	if err != nil {
		return QuickBooksItemsResult{}, err
	}
	var taxCodes map[string]string
	if settingsList {
		taxCodes, err = loadListImportTaxCodes(txApp, companyID)
		if err != nil {
			return QuickBooksItemsResult{}, err
		}
	}
	res := QuickBooksItemsResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksItemsPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  emptySubledgerIDs(),
		Summary:     QuickBooksItemsSummary{Rows: len(file.Rows)},
	}
	for i, row := range file.Rows {
		if ctx != nil && ctx.Err() != nil {
			return QuickBooksItemsResult{}, ctx.Err()
		}
		rowNum := subledgerRowNum(row.Row, i)
		name := strings.TrimSpace(row.Name)
		if name == "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "name is required."})
			continue
		}
		sku := strings.TrimSpace(row.SKU)
		if sku != "" {
			if _, exists := seenSKU[sku]; exists {
				res.Summary.SkippedExisting++
				res.PreviewRows = append(res.PreviewRows, QuickBooksItemsPreviewRow{
					Row: rowNum, SKU: sku, Name: name, Action: QuickBooksChartActionSkipExists,
				})
				continue
			}
			seenSKU[sku] = true
		}
		errorsBefore := len(res.Errors)
		itemType, tracks, typeErr := deriveItemType(row)
		if typeErr != "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: typeErr})
		}
		income, expense, invAsset, cogs := resolveItemAccounts(&res, accounts, row, rowNum)
		taxCode := strings.TrimSpace(row.DefaultTaxCode)
		taxID := taxCodes[taxCode]
		if taxCode != "" && taxID == "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Tax code '%s' not found.", strings.TrimSpace(row.DefaultTaxCode)),
			})
		}
		if row.HasDefaultPrice && row.DefaultPriceCents < 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "default_price must be non-negative."})
		}
		if reorder := strings.TrimSpace(row.ReorderPoint); reorder != "" && !inventoryQtyPattern.MatchString(reorder) {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "reorder_point is not a valid quantity."})
		}
		var categoryID string
		if catName := strings.TrimSpace(row.ItemCategory); catName != "" {
			key := strings.ToLower(catName)
			if id, ok := categories[key]; ok {
				categoryID = id
			} else if commit {
				createdID, err := createImportedItemCategory(txApp, companyID, catName, "", true)
				if err != nil {
					if settingsList {
						err = listImportSaveError(err)
					}
					return res, err
				}
				categories[key] = createdID.Id
				categoryID = createdID.Id
			}
		}
		res.PreviewRows = append(res.PreviewRows, QuickBooksItemsPreviewRow{
			Row: rowNum, SKU: sku, Name: name, Action: QuickBooksChartActionCreate,
		})
		if !commit || len(res.Errors) > errorsBefore {
			continue
		}
		pubID, err := NextSequence(txApp, quickBooksItemSeqScope)
		if err != nil {
			return QuickBooksItemsResult{}, err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionItems)
		if err != nil {
			return QuickBooksItemsResult{}, fmt.Errorf("load items collection: %w", err)
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		if categoryID != "" {
			rec.Set("item_category", categoryID)
		}
		rec.Set("sku", sku)
		rec.Set("name", name)
		rec.Set("description", row.Description)
		rec.Set("type", itemType)
		rec.Set("track_inventory", tracks)
		if income != nil {
			rec.Set("income_account", income.Id)
		}
		if expense != nil {
			rec.Set("expense_account", expense.Id)
		}
		if tracks && invAsset != nil {
			rec.Set("inventory_asset_account", invAsset.Id)
		}
		if tracks && cogs != nil {
			rec.Set("cogs_account", cogs.Id)
		}
		price := int64(0)
		if row.HasDefaultPrice && row.DefaultPriceCents > 0 {
			price = row.DefaultPriceCents
		}
		rec.Set("default_price_cents", price)
		if taxID != "" {
			rec.Set("default_tax_code", taxID)
		}
		if reorder := strings.TrimSpace(row.ReorderPoint); reorder != "" {
			rec.Set("reorder_point", reorder)
		}
		rec.Set("qty_on_hand", "0")
		rec.Set("avg_cost_cents", int64(0))
		rec.Set("is_active", true)
		if err := txApp.Save(rec); err != nil {
			if settingsList {
				return res, listImportSaveError(fmt.Errorf("create item %q: %w", name, err))
			}
			return res, fmt.Errorf("create item %q: %w", name, err)
		}
		res.Summary.Created++
		res.CreatedIDs = append(res.CreatedIDs, pubID)
	}
	return res, nil
}

func deriveItemType(row quickbooks.ItemRow) (string, bool, string) {
	itemType := "service"
	if row.IsInventory {
		itemType = "inventory"
	}
	if raw := strings.ToLower(strings.TrimSpace(row.Type)); raw != "" {
		switch raw {
		case "inventory", "non_inventory", "service", "other_charge", "bundle":
			itemType = raw
		default:
			return "", false, fmt.Sprintf("Unknown type '%s'. Valid values: %s", raw, validItemTypes)
		}
	}
	return itemType, row.IsInventory || itemType == "inventory", ""
}

func resolveItemAccounts(res *QuickBooksItemsResult, accounts map[string]*core.Record, row quickbooks.ItemRow, rowNum int) (*core.Record, *core.Record, *core.Record, *core.Record) {
	resolve := func(code, field string) *core.Record {
		code = strings.TrimSpace(code)
		if code == "" {
			return nil
		}
		acc, ok := accounts[code]
		if !ok {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Account code '%s' for %s not found.", code, field),
			})
			return nil
		}
		return acc
	}
	return resolve(row.IncomeAccountCode, "income_account_code"),
		resolve(row.ExpenseAccountCode, "expense_account_code"),
		resolve(row.InventoryAssetAccountCode, "inventory_asset_account_code"),
		resolve(row.COGSAccountCode, "cogs_account_code")
}

func loadItemSKUs(txApp core.App, companyID string, includeDeleted bool) (map[string]bool, error) {
	filter := "company = {:company} && sku != ''"
	if !includeDeleted {
		filter += " && deleted_at = ''"
	}
	recs, err := txApp.FindRecordsByFilter(
		CollectionItems,
		filter,
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load item skus: %w", err)
	}
	out := make(map[string]bool, len(recs))
	for _, rec := range recs {
		if sku := rec.GetString("sku"); sku != "" {
			out[sku] = true
		}
	}
	return out, nil
}

func loadItemCategories(txApp core.App, companyID string) (map[string]string, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionItemCategories,
		"company = {:company}",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load item categories: %w", err)
	}
	out := make(map[string]string, len(recs))
	for _, rec := range recs {
		out[strings.ToLower(rec.GetString("name"))] = rec.Id
	}
	return out, nil
}

func createImportedItemCategory(txApp core.App, companyID, name, parentID string, active bool) (*core.Record, error) {
	pubID, err := NextSequence(txApp, quickBooksItemCategorySeqScope)
	if err != nil {
		return nil, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionItemCategories)
	if err != nil {
		return nil, fmt.Errorf("load item_categories collection: %w", err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("name", name)
	rec.Set("parent", parentID)
	rec.Set("is_active", active)
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("create item category %q: %w", name, err)
	}
	return rec, nil
}

// PreviewQuickBooksOpenInvoices evaluates open invoices without writing
// invoices, journals, contacts, or balances.
func (s *Service) PreviewQuickBooksOpenInvoices(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	useOriginalDates bool,
	file quickbooks.OpenInvoicesFile,
) (QuickBooksOpenInvoicesResult, error) {
	return s.runQuickBooksOpenInvoices(ctx, actor, companyID, conversionDate, useOriginalDates, file, false)
}

// CommitQuickBooksOpenInvoices posts each open invoice (DR Accounts Receivable,
// CR Opening Balance Equity) inside one transaction. A duplicate invoice number
// rolls the whole batch back.
func (s *Service) CommitQuickBooksOpenInvoices(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	useOriginalDates bool,
	file quickbooks.OpenInvoicesFile,
) (QuickBooksOpenInvoicesResult, error) {
	return s.runQuickBooksOpenInvoices(ctx, actor, companyID, conversionDate, useOriginalDates, file, true)
}

func (s *Service) runQuickBooksOpenInvoices(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	useOriginalDates bool,
	file quickbooks.OpenInvoicesFile,
	commit bool,
) (QuickBooksOpenInvoicesResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksOpenInvoicesResult{}, err
	}
	parsedDate, err := parseConversionDate(conversionDate)
	if err != nil {
		return QuickBooksOpenInvoicesResult{}, err
	}
	if err := boundedRowCount(len(file.Rows)); err != nil {
		return QuickBooksOpenInvoicesResult{}, err
	}
	var result QuickBooksOpenInvoicesResult
	err = s.runQuickBooksSubledger(ctx, "open invoices", func(txApp core.App) error {
		var runErr error
		result, runErr = s.quickBooksOpenInvoicesInTx(ctx, txApp, actor, companyID, parsedDate, useOriginalDates, file, commit)
		return runErr
	})
	return finishSubledgerAbort(result, err, func(res *QuickBooksOpenInvoicesResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Summary.Created = 0
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}

type plannedInvoice struct {
	rowNum    int
	contact   *core.Record
	invoiceNo string
	date      DateOnly
	due       DateOnly
	cents     int64
	memo      string
	customer  string
}

func (s *Service) quickBooksOpenInvoicesInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	conversionDate DateOnly,
	useOriginalDates bool,
	file quickbooks.OpenInvoicesFile,
	commit bool,
) (QuickBooksOpenInvoicesResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
	if err != nil {
		return QuickBooksOpenInvoicesResult{}, err
	}
	res := QuickBooksOpenInvoicesResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksOpenInvoicesPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  emptySubledgerIDs(),
		Summary:     QuickBooksOpenInvoicesSummary{Rows: len(file.Rows)},
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksOpenInvoicesResult{}, err
	}
	obe := book.openingBalanceEquity()
	if obe == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingOpeningBalanceEquityInvoices})
		return res, nil
	}
	ar := book.systemBySubtype(string(quickbooks.SubtypeAccountsReceivable))
	if ar == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingSystemAR})
		return res, nil
	}
	plans := make([]plannedInvoice, 0, len(file.Rows))
	dates := make([]DateOnly, 0, len(file.Rows))
	customers := map[string]*core.Record{}
	for i, row := range file.Rows {
		if ctx != nil && ctx.Err() != nil {
			return QuickBooksOpenInvoicesResult{}, ctx.Err()
		}
		rowNum := subledgerRowNum(row.Row, i)
		name := strings.TrimSpace(row.CustomerDisplayName)
		invoiceNo := strings.TrimSpace(row.InvoiceNo)
		if name == "" || invoiceNo == "" || !row.HasBalance {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "customer_display_name, invoice_no and balance_remaining are required."})
			continue
		}
		if row.BalanceRemainingCents <= 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "balance_remaining must be greater than zero."})
			continue
		}
		if row.BalanceRemainingCents > MaxSafeCents || utf8.RuneCountInString(invoiceNo) > 120 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "amount exceeds supported cent range."})
			continue
		}
		cacheKey := name
		if row.ContactRecordID != "" {
			cacheKey = "\x00" + row.ContactRecordID
		}
		contact := customers[cacheKey]
		if contact == nil {
			var err error
			if row.ContactRecordID != "" {
				contact, err = findContactByRecordID(txApp, tenant.Company.Id, row.ContactRecordID, true)
			} else {
				contact, err = findContactByRole(txApp, tenant.Company.Id, name, true)
			}
			if err != nil {
				return QuickBooksOpenInvoicesResult{}, err
			}
			if contact != nil {
				customers[cacheKey] = contact
			}
		}
		if contact == nil && row.ContactRecordID != "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("'%s' is not an active customer in this company.", name),
			})
			continue
		}
		if contact == nil {
			if !file.AutoCreateMissingCustomers {
				res.Errors = append(res.Errors, quickbooks.Diagnostic{
					Row:     rowNum,
					Message: fmt.Sprintf("Customer '%s' not found. Import customers before open invoices.", name),
				})
				continue
			}
			if commit {
				var err error
				contact, err = createAutoCustomer(txApp, tenant, name)
				if err != nil {
					return res, err
				}
				customers[name] = contact
			}
		}
		invoiceDate, err := resolveOriginalDate(useOriginalDates, row.InvoiceDate, conversionDate)
		if err != nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "invoice_date " + err.Error()})
			continue
		}
		due, err := resolveDueDate(row.DueDate, invoiceDate)
		if err != nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "due_date " + err.Error()})
			continue
		}
		memo := strings.TrimSpace(row.Memo)
		if memo == "" {
			memo = openingDocumentMemo
		}
		res.PreviewRows = append(res.PreviewRows, QuickBooksOpenInvoicesPreviewRow{
			Row:         rowNum,
			Customer:    name,
			InvoiceNo:   invoiceNo,
			InvoiceDate: string(invoiceDate),
			Balance:     quickbooks.FormatCentsLabel(row.BalanceRemainingCents),
		})
		res.Summary.TotalARCents += row.BalanceRemainingCents
		if contact == nil && commit {
			return res, fmt.Errorf("create customer %q: missing contact", name)
		}
		plans = append(plans, plannedInvoice{
			rowNum: rowNum, contact: contact, invoiceNo: invoiceNo, date: invoiceDate, due: due,
			cents: row.BalanceRemainingCents, memo: memo, customer: name,
		})
		dates = append(dates, invoiceDate)
	}
	if !commit || len(plans) == 0 {
		return res, nil
	}
	if _, err := checkPeriodDates(tenant.Company, dates, true); err != nil {
		return QuickBooksOpenInvoicesResult{}, err
	}
	nowUTC := time.Now().UTC()
	for _, plan := range plans {
		if err := guardQuickBooksOpeningContact(txApp, tenant.Company.Id, plan.contact, true); err != nil {
			return QuickBooksOpenInvoicesResult{}, err
		}
		pubID, err := NextSequence(txApp, quickBooksInvoiceSeqScope)
		if err != nil {
			return QuickBooksOpenInvoicesResult{}, err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionInvoices)
		if err != nil {
			return QuickBooksOpenInvoicesResult{}, err
		}
		invoice := core.NewRecord(col)
		invoice.Set("public_id", pubID)
		invoice.Set("company", tenant.Company.Id)
		invoice.Set("contact", plan.contact.Id)
		invoice.Set("invoice_no", plan.invoiceNo)
		invoice.Set("invoice_date", string(plan.date))
		invoice.Set("due_date", string(plan.due))
		invoice.Set("status", "draft")
		invoice.Set("subtotal_cents", plan.cents)
		invoice.Set("tax_cents", int64(0))
		invoice.Set("total_cents", plan.cents)
		invoice.Set("amount_paid_cents", int64(0))
		invoice.Set("memo", truncateReplayText(plan.memo, maxLongTextBytes))
		invoice.Set("is_opening_balance", true)
		if err := saveObservedDraft(txApp, tenant, invoice, "invoice"); err != nil {
			if conflict := documentConflict(err, "invoice_no"); conflict != nil {
				return res, conflict
			}
			return res, fmt.Errorf("save invoice %s: %w", plan.invoiceNo, err)
		}
		if err := createOpeningDocumentLine(txApp, CollectionInvoiceLines, quickBooksInvoiceLineSeqScope, "invoice", tenant.Company.Id, invoice.Id, obe.Id, fmt.Sprintf("Opening balance — QB invoice %s", plan.invoiceNo), plan.cents); err != nil {
			return res, err
		}
		entry, _, err := postQuickBooksSubledgerJournal(txApp, tenant, plan.date, fmt.Sprintf("Invoice %s — %s", plan.invoiceNo, plan.customer), "invoice", pubID, true, []qbJournalLine{
			{account: ar, debit: plan.cents, memo: "AR — " + plan.customer, contact: plan.contact.Id},
			{account: obe, credit: plan.cents, memo: fmt.Sprintf("Opening balance — QB invoice %s", plan.invoiceNo)},
		}, nowUTC)
		if err != nil {
			return res, err
		}
		invoice.Set("status", "posted")
		invoice.Set("posted_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			invoice.Set("posted_by_user", staffID)
		}
		invoice.Set("journal_entry", entry.Id)
		if err := txApp.Save(invoice); err != nil {
			return res, fmt.Errorf("link invoice journal: %w", err)
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "invoice.posted", "invoice", invoice.Id, map[string]any{
			"invoice_no": invoice.GetString("invoice_no"), "journal_id": entry.GetInt64("public_id"), "total_cents": plan.cents,
		}); err != nil {
			return res, err
		}
		res.Summary.Created++
		res.CreatedIDs = append(res.CreatedIDs, pubID)
	}
	return res, nil
}

func createAutoCustomer(txApp core.App, tenant *access.AuthorizedTenant, name string) (*core.Record, error) {
	pubID, err := NextSequence(txApp, quickBooksContactSeqScope)
	if err != nil {
		return nil, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionContacts)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", tenant.Company.Id)
	rec.Set("display_name", name)
	rec.Set("is_customer", true)
	rec.Set("is_vendor", false)
	rec.Set("is_employee", false)
	rec.Set("is_active", true)
	if err := saveObservedDraft(txApp, tenant, rec, "contact"); err != nil {
		return nil, fmt.Errorf("auto-create customer %q: %w", name, err)
	}
	return rec, nil
}

// PreviewQuickBooksOpenBills evaluates open bills without writing.
func (s *Service) PreviewQuickBooksOpenBills(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	useOriginalDates bool,
	file quickbooks.OpenBillsFile,
) (QuickBooksOpenBillsResult, error) {
	return s.runQuickBooksOpenBills(ctx, actor, companyID, conversionDate, useOriginalDates, file, false)
}

// CommitQuickBooksOpenBills posts each open bill (DR Opening Balance Equity,
// CR Accounts Payable) inside one transaction. Vendors are never auto-created.
// A duplicate bill number rolls the whole batch back.
func (s *Service) CommitQuickBooksOpenBills(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	useOriginalDates bool,
	file quickbooks.OpenBillsFile,
) (QuickBooksOpenBillsResult, error) {
	return s.runQuickBooksOpenBills(ctx, actor, companyID, conversionDate, useOriginalDates, file, true)
}

func (s *Service) runQuickBooksOpenBills(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	useOriginalDates bool,
	file quickbooks.OpenBillsFile,
	commit bool,
) (QuickBooksOpenBillsResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksOpenBillsResult{}, err
	}
	parsedDate, err := parseConversionDate(conversionDate)
	if err != nil {
		return QuickBooksOpenBillsResult{}, err
	}
	if err := boundedRowCount(len(file.Rows)); err != nil {
		return QuickBooksOpenBillsResult{}, err
	}
	var result QuickBooksOpenBillsResult
	err = s.runQuickBooksSubledger(ctx, "open bills", func(txApp core.App) error {
		var runErr error
		result, runErr = s.quickBooksOpenBillsInTx(ctx, txApp, actor, companyID, parsedDate, useOriginalDates, file, commit)
		return runErr
	})
	return finishSubledgerAbort(result, err, func(res *QuickBooksOpenBillsResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Summary.Created = 0
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}

type plannedBill struct {
	rowNum  int
	contact *core.Record
	billNo  string
	ref     string
	date    DateOnly
	due     DateOnly
	cents   int64
	memo    string
	vendor  string
}

func (s *Service) quickBooksOpenBillsInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	conversionDate DateOnly,
	useOriginalDates bool,
	file quickbooks.OpenBillsFile,
	commit bool,
) (QuickBooksOpenBillsResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
	if err != nil {
		return QuickBooksOpenBillsResult{}, err
	}
	res := QuickBooksOpenBillsResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksOpenBillsPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  emptySubledgerIDs(),
		Summary:     QuickBooksOpenBillsSummary{Rows: len(file.Rows)},
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksOpenBillsResult{}, err
	}
	obe := book.openingBalanceEquity()
	if obe == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingOpeningBalanceEquity})
		return res, nil
	}
	ap := book.systemBySubtype(string(quickbooks.SubtypeAccountsPayable))
	if ap == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingSystemAP})
		return res, nil
	}
	plans := make([]plannedBill, 0, len(file.Rows))
	dates := make([]DateOnly, 0, len(file.Rows))
	for i, row := range file.Rows {
		if ctx != nil && ctx.Err() != nil {
			return QuickBooksOpenBillsResult{}, ctx.Err()
		}
		rowNum := subledgerRowNum(row.Row, i)
		name := strings.TrimSpace(row.VendorDisplayName)
		billNo := strings.TrimSpace(row.BillNo)
		if name == "" || billNo == "" || !row.HasBalance {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "vendor_display_name, bill_no and balance_remaining are required."})
			continue
		}
		if row.BalanceRemainingCents <= 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "balance_remaining must be greater than zero."})
			continue
		}
		if row.BalanceRemainingCents > MaxSafeCents || utf8.RuneCountInString(billNo) > 120 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "amount exceeds supported cent range."})
			continue
		}
		var contact *core.Record
		if row.ContactRecordID != "" {
			contact, err = findContactByRecordID(txApp, tenant.Company.Id, row.ContactRecordID, false)
		} else {
			contact, err = findContactByRole(txApp, tenant.Company.Id, name, false)
		}
		if err != nil {
			return QuickBooksOpenBillsResult{}, err
		}
		if contact == nil {
			message := fmt.Sprintf("Vendor '%s' not found. Import vendors before open bills.", name)
			if row.ContactRecordID != "" {
				message = fmt.Sprintf("'%s' is not an active vendor in this company.", name)
			}
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: message})
			continue
		}
		billDate, err := resolveOriginalDate(useOriginalDates, row.BillDate, conversionDate)
		if err != nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "bill_date " + err.Error()})
			continue
		}
		due, err := resolveDueDate(row.DueDate, billDate)
		if err != nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "due_date " + err.Error()})
			continue
		}
		memo := strings.TrimSpace(row.Memo)
		if memo == "" {
			memo = openingDocumentMemo
		}
		res.PreviewRows = append(res.PreviewRows, QuickBooksOpenBillsPreviewRow{
			Row: rowNum, Vendor: name, BillNo: billNo, BillDate: string(billDate),
			Balance: quickbooks.FormatCentsLabel(row.BalanceRemainingCents),
		})
		res.Summary.TotalAPCents += row.BalanceRemainingCents
		plans = append(plans, plannedBill{
			rowNum: rowNum, contact: contact, billNo: billNo, ref: strings.TrimSpace(row.VendorReference),
			date: billDate, due: due, cents: row.BalanceRemainingCents, memo: memo, vendor: name,
		})
		dates = append(dates, billDate)
	}
	if !commit || len(plans) == 0 {
		return res, nil
	}
	if _, err := checkPeriodDates(tenant.Company, dates, true); err != nil {
		return QuickBooksOpenBillsResult{}, err
	}
	nowUTC := time.Now().UTC()
	for _, plan := range plans {
		if err := guardQuickBooksOpeningContact(txApp, tenant.Company.Id, plan.contact, false); err != nil {
			return QuickBooksOpenBillsResult{}, err
		}
		pubID, err := NextSequence(txApp, quickBooksBillSeqScope)
		if err != nil {
			return QuickBooksOpenBillsResult{}, err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionBills)
		if err != nil {
			return QuickBooksOpenBillsResult{}, err
		}
		bill := core.NewRecord(col)
		bill.Set("public_id", pubID)
		bill.Set("company", tenant.Company.Id)
		bill.Set("contact", plan.contact.Id)
		bill.Set("bill_type", "vendor")
		bill.Set("bill_no", plan.billNo)
		bill.Set("vendor_reference", plan.ref)
		bill.Set("bill_date", string(plan.date))
		bill.Set("due_date", string(plan.due))
		bill.Set("status", "draft")
		bill.Set("subtotal_cents", plan.cents)
		bill.Set("tax_cents", int64(0))
		bill.Set("total_cents", plan.cents)
		bill.Set("amount_paid_cents", int64(0))
		bill.Set("memo", truncateReplayText(plan.memo, maxLongTextBytes))
		bill.Set("is_opening_balance", true)
		if err := saveObservedDraft(txApp, tenant, bill, "bill"); err != nil {
			if conflict := documentConflict(err, "bill_no"); conflict != nil {
				return res, conflict
			}
			return res, fmt.Errorf("save bill %s: %w", plan.billNo, err)
		}
		if err := createOpeningDocumentLine(txApp, CollectionBillLines, quickBooksBillLineSeqScope, "bill", tenant.Company.Id, bill.Id, obe.Id, fmt.Sprintf("Opening balance — QB bill %s", plan.billNo), plan.cents); err != nil {
			return res, err
		}
		entry, _, err := postQuickBooksSubledgerJournal(txApp, tenant, plan.date, fmt.Sprintf("Bill %s — %s", plan.billNo, plan.vendor), "bill", pubID, true, []qbJournalLine{
			{account: obe, debit: plan.cents, memo: fmt.Sprintf("Opening balance — QB bill %s", plan.billNo)},
			{account: ap, credit: plan.cents, memo: "Bill — " + plan.vendor, contact: plan.contact.Id},
		}, nowUTC)
		if err != nil {
			return res, err
		}
		bill.Set("status", "posted")
		bill.Set("posted_at", nowUTC)
		if staffID := staffUserID(tenant.Principal); staffID != "" {
			bill.Set("posted_by_user", staffID)
		}
		bill.Set("journal_entry", entry.Id)
		if err := txApp.Save(bill); err != nil {
			return res, fmt.Errorf("link bill journal: %w", err)
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "bill.posted", "bill", bill.Id, map[string]any{
			"bill_no": bill.GetString("bill_no"), "journal_id": entry.GetInt64("public_id"), "total_cents": plan.cents,
		}); err != nil {
			return res, err
		}
		res.Summary.Created++
		res.CreatedIDs = append(res.CreatedIDs, pubID)
	}
	return res, nil
}

func createOpeningDocumentLine(txApp core.App, collection, seqScope, parentField, companyID, parentID, accountID, description string, cents int64) error {
	pubID, err := NextSequence(txApp, seqScope)
	if err != nil {
		return err
	}
	col, err := txApp.FindCollectionByNameOrId(collection)
	if err != nil {
		return fmt.Errorf("load %s collection: %w", collection, err)
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set(parentField, parentID)
	rec.Set("account", accountID)
	rec.Set("description", truncateReplayText(description, maxLongTextBytes))
	rec.Set("quantity", "1.0000")
	rec.Set("unit_price_cents", cents)
	rec.Set("line_subtotal_cents", cents)
	rec.Set("line_tax_cents", int64(0))
	rec.Set("line_total_cents", cents)
	rec.Set("line_order", 0)
	if err := txApp.Save(rec); err != nil {
		return fmt.Errorf("save %s line: %w", collection, err)
	}
	return nil
}

func resolveOriginalDate(useOriginal bool, raw string, fallback DateOnly) (DateOnly, error) {
	raw = strings.TrimSpace(raw)
	if useOriginal && raw != "" {
		parsed, ok := parseQuickBooksDate(raw)
		if !ok {
			return "", fmt.Errorf("%q is not a valid date", raw)
		}
		return parsed, nil
	}
	return fallback, nil
}

func resolveDueDate(raw string, fallback DateOnly) (DateOnly, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return fallback, nil
	}
	parsed, ok := parseQuickBooksDate(raw)
	if !ok {
		return "", fmt.Errorf("%q is not a valid date", raw)
	}
	return parsed, nil
}

// PreviewQuickBooksInventoryOpening evaluates opening quantities without
// writing stock adjustments, item quantities, or journals.
func (s *Service) PreviewQuickBooksInventoryOpening(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	file quickbooks.InventoryOpeningFile,
) (QuickBooksInventoryOpeningResult, error) {
	return s.runQuickBooksInventoryOpening(ctx, actor, companyID, conversionDate, file, false)
}

// CommitQuickBooksInventoryOpening posts one opening stock adjustment when
// every row is valid: DR each item's inventory asset (or the company Inventory
// Asset account), CR Opening Balance Equity.
func (s *Service) CommitQuickBooksInventoryOpening(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	file quickbooks.InventoryOpeningFile,
) (QuickBooksInventoryOpeningResult, error) {
	return s.runQuickBooksInventoryOpening(ctx, actor, companyID, conversionDate, file, true)
}

func (s *Service) runQuickBooksInventoryOpening(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	file quickbooks.InventoryOpeningFile,
	commit bool,
) (QuickBooksInventoryOpeningResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	parsedDate, err := parseConversionDate(conversionDate)
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	if err := boundedRowCount(len(file.Rows)); err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	var result QuickBooksInventoryOpeningResult
	err = s.runQuickBooksSubledger(ctx, "inventory opening", func(txApp core.App) error {
		var runErr error
		result, runErr = s.quickBooksInventoryOpeningInTx(ctx, txApp, actor, companyID, parsedDate, file, commit, false)
		return runErr
	})
	return finishSubledgerAbort(result, err, func(res *QuickBooksInventoryOpeningResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}

type plannedInventoryLine struct {
	item  *core.Record
	qty   string
	unit  int64
	value int64
	asset *core.Record
}

func (s *Service) quickBooksInventoryOpeningInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	conversionDate DateOnly,
	file quickbooks.InventoryOpeningFile,
	commit bool,
	manual bool,
) (QuickBooksInventoryOpeningResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	res := QuickBooksInventoryOpeningResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksInventoryOpeningPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  emptySubledgerIDs(),
		Summary:     QuickBooksInventoryOpeningSummary{Rows: len(file.Rows)},
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	obe := book.openingBalanceEquity()
	if obe == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingOpeningBalanceEquity})
		return res, nil
	}
	companyInventory := book.inventoryAsset()
	if companyInventory == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingInventoryAsset})
		return res, nil
	}
	otherOrigin := manualOpeningInventoryNotes
	if manual {
		otherOrigin = openingInventoryNotes
	}
	existing, err := previouslyImportedOpeningStock(txApp, companyID, otherOrigin)
	if err != nil {
		return res, err
	}
	accepted := make([]plannedInventoryLine, 0, len(file.Rows))
	for i, row := range file.Rows {
		if ctx != nil && ctx.Err() != nil {
			return QuickBooksInventoryOpeningResult{}, ctx.Err()
		}
		rowNum := subledgerRowNum(row.Row, i)
		sku := strings.TrimSpace(row.SKU)
		if sku == "" || !row.HasUnitCost || strings.TrimSpace(row.QtyOnHand) == "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "sku, qty_on_hand and unit_cost are required."})
			continue
		}
		if row.UnitCostCents < 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "unit_cost must be non-negative."})
			continue
		}
		qty, qtyErr := parsePositiveQty(row.QtyOnHand)
		if qtyErr != nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "qty_on_hand must be greater than zero."})
			continue
		}
		item, err := findItemBySKU(txApp, tenant.Company.Id, sku)
		if err != nil {
			return QuickBooksInventoryOpeningResult{}, err
		}
		if item == nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Item SKU '%s' not found. Import items before inventory opening balances.", sku),
			})
			continue
		}
		if existing[item.Id] {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "This SKU already has an opening inventory posting from the other import workflow."})
			continue
		}
		if !item.GetBool("track_inventory") {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Item '%s' (SKU %s) does not track inventory.", item.GetString("name"), sku),
			})
			continue
		}
		value, err := Cents(row.UnitCostCents).MultiplyDecimal(qty, RoundHalfAwayFromZero)
		if err != nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "amount exceeds supported cent range."})
			continue
		}
		asset := companyInventory
		if assetID := strings.TrimSpace(item.GetString("inventory_asset_account")); assetID != "" {
			if chosen := book.byID[assetID]; chosen != nil {
				asset = chosen
			}
		}
		res.Summary.Accepted++
		res.Summary.TotalValueCents += int64(value)
		res.PreviewRows = append(res.PreviewRows, QuickBooksInventoryOpeningPreviewRow{
			Row: rowNum, SKU: sku, Item: item.GetString("name"), Qty: formatQtyLabel(qty),
			UnitCost: quickbooks.FormatCentsLabel(row.UnitCostCents),
			Value:    quickbooks.FormatCentsLabel(int64(value)),
		})
		accepted = append(accepted, plannedInventoryLine{item: item, qty: qty, unit: row.UnitCostCents, value: int64(value), asset: asset})
	}
	if !commit || len(res.Errors) > 0 || len(accepted) == 0 {
		return res, nil
	}
	if _, err := checkPeriodDates(tenant.Company, []DateOnly{conversionDate}, true); err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	if manual {
		id, err := postManualOpeningStock(txApp, tenant, conversionDate, obe, accepted)
		if err != nil {
			return res, err
		}
		res.CreatedIDs = append(res.CreatedIDs, id)
		return res, nil
	}
	nowUTC := time.Now().UTC()
	adjNoSeq, err := NextSequence(txApp, "stock_adjustments.no:"+tenant.Company.Id)
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	adjNo := fmt.Sprintf("ADJ-%06d", adjNoSeq)
	adjPub, err := NextSequence(txApp, quickBooksStockAdjSeqScope)
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	adjCol, err := txApp.FindCollectionByNameOrId(CollectionStockAdjustments)
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	adj := core.NewRecord(adjCol)
	adj.Set("public_id", adjPub)
	adj.Set("company", tenant.Company.Id)
	adj.Set("adjustment_no", adjNo)
	adj.Set("adjustment_date", string(conversionDate))
	adj.Set("reason", "opening_balance")
	adj.Set("notes", openingInventoryNotes)
	adj.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		adj.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(adj); err != nil {
		if conflict := documentConflict(err, "adjustment_no"); conflict != nil {
			return res, conflict
		}
		return res, fmt.Errorf("save stock adjustment: %w", err)
	}
	lineCol, err := txApp.FindCollectionByNameOrId(CollectionStockAdjustmentLines)
	if err != nil {
		return QuickBooksInventoryOpeningResult{}, err
	}
	totals := map[string]int64{}
	var grand int64
	for i, line := range accepted {
		linePub, err := NextSequence(txApp, quickBooksStockAdjLineSeqScope)
		if err != nil {
			return QuickBooksInventoryOpeningResult{}, err
		}
		rec := core.NewRecord(lineCol)
		rec.Set("public_id", linePub)
		rec.Set("company", tenant.Company.Id)
		rec.Set("stock_adjustment", adj.Id)
		rec.Set("item", line.item.Id)
		rec.Set("qty_change", line.qty)
		rec.Set("unit_cost_cents", line.unit)
		rec.Set("value_cents", line.value)
		rec.Set("line_order", i)
		if err := txApp.Save(rec); err != nil {
			return res, fmt.Errorf("save stock adjustment line: %w", err)
		}
		if err := applyInventoryReceipt(line.item, line.qty, line.unit, line.value); err != nil {
			return res, err
		}
		if err := txApp.Save(line.item); err != nil {
			return res, fmt.Errorf("update item quantity: %w", err)
		}
		totals[line.asset.Id] += line.value
		grand += line.value
	}
	if grand > 0 {
		journalLines := make([]qbJournalLine, 0, len(totals)+1)
		ids := make([]string, 0, len(totals))
		for id, amount := range totals {
			if amount > 0 {
				ids = append(ids, id)
			}
		}
		sortStrings(ids)
		for _, id := range ids {
			journalLines = append(journalLines, qbJournalLine{
				account: book.byID[id],
				debit:   totals[id],
				memo:    "Opening inventory balance",
			})
		}
		journalLines = append(journalLines, qbJournalLine{account: obe, credit: grand, memo: "Opening inventory balance"})
		entry, _, err := postQuickBooksSubledgerJournal(txApp, tenant, conversionDate, fmt.Sprintf("Stock adjustment %s — Opening balance", adjNo), "stock_adjustment", adjPub, true, journalLines, nowUTC)
		if err != nil {
			return res, err
		}
		adj.Set("journal_entry", entry.Id)
		if err := txApp.Save(adj); err != nil {
			return res, fmt.Errorf("link stock adjustment journal: %w", err)
		}
	}
	res.CreatedIDs = append(res.CreatedIDs, adjPub)
	return res, nil
}

func findItemBySKU(txApp core.App, companyID, sku string) (*core.Record, error) {
	recs, err := txApp.FindRecordsByFilter(
		CollectionItems,
		"company = {:company} && sku = {:sku} && deleted_at = ''",
		"public_id",
		1,
		0,
		dbx.Params{"company": companyID, "sku": sku},
	)
	if err != nil {
		return nil, fmt.Errorf("lookup item sku %q: %w", sku, err)
	}
	if len(recs) == 0 {
		return nil, nil
	}
	return recs[0], nil
}

func parsePositiveQty(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !positiveQtyPattern.MatchString(raw) {
		return "", fmt.Errorf("invalid quantity")
	}
	rat, err := parseFixedDecimal(raw)
	if err != nil || rat.Sign() <= 0 {
		return "", fmt.Errorf("invalid quantity")
	}
	return raw, nil
}

func applyInventoryReceipt(item *core.Record, qty string, unit, value int64) error {
	current := strings.TrimSpace(item.GetString("qty_on_hand"))
	if current == "" || qtyIsZero(current) {
		item.Set("qty_on_hand", qty)
		item.Set("avg_cost_cents", unit)
		return nil
	}
	oldRat, err := parseFixedDecimal(current)
	if err != nil {
		return fmt.Errorf("%w: stored qty_on_hand %q", ErrInvalidDecimal, current)
	}
	addRat, err := parseFixedDecimal(qty)
	if err != nil {
		return err
	}
	oldAvg, err := int64FromRecord(item, "avg_cost_cents")
	if err != nil {
		oldAvg = 0
	}
	cost := new(big.Rat).Mul(oldRat, new(big.Rat).SetInt64(oldAvg))
	cost.Add(cost, new(big.Rat).SetInt64(value))
	newQty := new(big.Rat).Add(oldRat, addRat)
	if newQty.Sign() == 0 {
		return fmt.Errorf("%w: inventory quantity is zero", ErrInvalidAmount)
	}
	avg := new(big.Rat).Quo(cost, newQty)
	rounded, err := roundHalfUpPositive(avg)
	if err != nil {
		return err
	}
	formatted, err := formatQtyRat(newQty)
	if err != nil {
		return err
	}
	item.Set("qty_on_hand", formatted)
	item.Set("avg_cost_cents", rounded)
	return nil
}

func qtyIsZero(raw string) bool {
	rat, err := parseFixedDecimal(strings.TrimSpace(raw))
	return err == nil && rat.Sign() == 0
}

func roundHalfUpPositive(r *big.Rat) (int64, error) {
	if r.Sign() < 0 {
		return 0, ErrAmountRange
	}
	num := new(big.Int).Set(r.Num())
	den := new(big.Int).Set(r.Denom())
	num.Add(num, new(big.Int).Div(den, big.NewInt(2)))
	q := new(big.Int).Quo(num, den)
	if !q.IsInt64() {
		return 0, ErrAmountRange
	}
	cents, err := NewCents(q.Int64())
	if err != nil {
		return 0, err
	}
	return int64(cents), nil
}

func formatQtyRat(r *big.Rat) (string, error) {
	scaled := new(big.Int).Mul(new(big.Int).Set(r.Num()), big.NewInt(10000))
	den := new(big.Int).Set(r.Denom())
	if new(big.Int).Rem(scaled, den).Sign() != 0 {
		return "", fmt.Errorf("%w: quantity exceeds 4 decimal places", ErrInvalidDecimal)
	}
	units := new(big.Int).Quo(scaled, den)
	neg := units.Sign() < 0
	units.Abs(units)
	whole := new(big.Int).Quo(units, big.NewInt(10000))
	frac := new(big.Int).Rem(units, big.NewInt(10000)).Int64()
	body := whole.String()
	if frac != 0 {
		body = fmt.Sprintf("%s.%04d", body, frac)
	}
	if neg {
		body = "-" + body
	}
	return body, nil
}

func formatQtyLabel(qty string) string {
	rat, err := parseFixedDecimal(qty)
	if err != nil {
		return qty
	}
	scaled := new(big.Rat).Mul(rat, big.NewRat(10000, 1))
	if !scaled.IsInt() {
		return qty
	}
	return fmt.Sprintf("%.4f", float64(scaled.Num().Int64())/10000)
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		j := i
		for j > 0 && values[j] < values[j-1] {
			values[j], values[j-1] = values[j-1], values[j]
			j--
		}
	}
}

// PreviewQuickBooksFixedAssets evaluates the fixed-asset register without
// writing assets, categories, or journals.
func (s *Service) PreviewQuickBooksFixedAssets(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	file quickbooks.FixedAssetsFile,
) (QuickBooksFixedAssetsResult, error) {
	return s.runQuickBooksFixedAssets(ctx, actor, companyID, conversionDate, file, false)
}

// CommitQuickBooksFixedAssets creates the asset register and one balanced
// opening journal on conversionDate when every row is valid.
func (s *Service) CommitQuickBooksFixedAssets(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	file quickbooks.FixedAssetsFile,
) (QuickBooksFixedAssetsResult, error) {
	return s.runQuickBooksFixedAssets(ctx, actor, companyID, conversionDate, file, true)
}

func (s *Service) runQuickBooksFixedAssets(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	file quickbooks.FixedAssetsFile,
	commit bool,
) (QuickBooksFixedAssetsResult, error) {
	if err := requireService(s, ctx); err != nil {
		return QuickBooksFixedAssetsResult{}, err
	}
	parsedDate, err := parseConversionDate(conversionDate)
	if err != nil {
		return QuickBooksFixedAssetsResult{}, err
	}
	if err := boundedRowCount(len(file.Rows)); err != nil {
		return QuickBooksFixedAssetsResult{}, err
	}
	var result QuickBooksFixedAssetsResult
	err = s.runQuickBooksSubledger(ctx, "fixed assets", func(txApp core.App) error {
		var runErr error
		result, runErr = s.quickBooksFixedAssetsInTx(ctx, txApp, actor, companyID, parsedDate, file, commit)
		return runErr
	})
	return finishSubledgerAbort(result, err, func(res *QuickBooksFixedAssetsResult) {
		res.CreatedIDs = emptySubledgerIDs()
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: "Import aborted: " + err.Error()})
	})
}

type plannedAsset struct {
	row         quickbooks.FixedAssetRow
	assetNo     string
	name        string
	cost        int64
	salvage     int64
	accum       int64
	acquired    DateOnly
	inService   DateOnly
	life        int
	hasLife     bool
	assetAcct   *core.Record
	accumAcct   *core.Record
	expenseAcct *core.Record
}

func (s *Service) quickBooksFixedAssetsInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	conversionDate DateOnly,
	file quickbooks.FixedAssetsFile,
	commit bool,
) (QuickBooksFixedAssetsResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
	if err != nil {
		return QuickBooksFixedAssetsResult{}, err
	}
	res := QuickBooksFixedAssetsResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksFixedAssetsPreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  emptySubledgerIDs(),
		Summary:     QuickBooksFixedAssetsSummary{Rows: len(file.Rows)},
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksFixedAssetsResult{}, err
	}
	obe := book.openingBalanceEquity()
	if obe == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: 0, Message: msgMissingOpeningBalanceEquity})
		return res, nil
	}
	accepted := make([]plannedAsset, 0, len(file.Rows))
	for i, row := range file.Rows {
		if ctx != nil && ctx.Err() != nil {
			return QuickBooksFixedAssetsResult{}, ctx.Err()
		}
		rowNum := subledgerRowNum(row.Row, i)
		assetNo := strings.TrimSpace(row.AssetNo)
		name := strings.TrimSpace(row.Name)
		assetCode := strings.TrimSpace(row.AssetAccountCode)
		acquiredRaw := strings.TrimSpace(row.AcquiredDate)
		if assetNo == "" || name == "" || assetCode == "" || acquiredRaw == "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "asset_no, name, asset_account_code and acquired_date are required."})
			continue
		}
		cost := int64(0)
		if row.HasCost {
			cost = row.CostCents
		}
		if cost <= 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "cost must be greater than zero."})
			continue
		}
		if cost > MaxSafeCents {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "amount exceeds supported cent range."})
			continue
		}
		acquired, ok := parseQuickBooksDate(acquiredRaw)
		if !ok {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: fmt.Sprintf("acquired_date %q is not a valid date", acquiredRaw)})
			continue
		}
		inService := acquired
		if raw := strings.TrimSpace(row.InServiceDate); raw != "" {
			parsed, ok := parseQuickBooksDate(raw)
			if !ok {
				res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: fmt.Sprintf("in_service_date %q is not a valid date", raw)})
				continue
			}
			inService = parsed
		}
		assetAcct := book.byCode[assetCode]
		if assetAcct == nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: fmt.Sprintf("Asset account code '%s' not found.", assetCode)})
			continue
		}
		salvage := int64(0)
		if row.HasSalvageValue && row.SalvageValueCents > 0 {
			salvage = row.SalvageValueCents
		}
		accum := int64(0)
		if row.HasAccumulatedDepreciation && row.AccumulatedDepreciationCents > 0 {
			accum = row.AccumulatedDepreciationCents
		}
		var accumAcct *core.Record
		if code := strings.TrimSpace(row.AccumDepreciationAccountCode); code != "" {
			accumAcct = book.byCode[code]
		}
		if accum > 0 && accumAcct == nil {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{Row: rowNum, Message: "accumulated_depreciation > 0 but accum_depreciation_account_code is missing or unknown."})
			continue
		}
		var expenseAcct *core.Record
		if code := strings.TrimSpace(row.DepreciationExpenseAccountCode); code != "" {
			expenseAcct = book.byCode[code]
		}
		life, hasLife := 0, false
		if raw := strings.TrimSpace(row.UsefulLifeMonths); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n >= 0 && n <= 1200 {
				life, hasLife = n, true
			}
		}
		net := cost - accum
		res.Summary.Accepted++
		res.Summary.TotalCostCents += cost
		res.Summary.TotalAccumulatedDepreciationCents += accum
		res.PreviewRows = append(res.PreviewRows, QuickBooksFixedAssetsPreviewRow{
			Row: rowNum, AssetNo: assetNo, Name: name,
			Cost:                    quickbooks.FormatCentsLabel(cost),
			AccumulatedDepreciation: quickbooks.FormatCentsLabel(accum),
			NetBookValue:            quickbooks.FormatCentsLabel(net),
		})
		accepted = append(accepted, plannedAsset{
			row: row, assetNo: assetNo, name: name, cost: cost, salvage: salvage, accum: accum,
			acquired: acquired, inService: inService, life: life, hasLife: hasLife,
			assetAcct: assetAcct, accumAcct: accumAcct, expenseAcct: expenseAcct,
		})
	}
	if !commit || len(res.Errors) > 0 || len(accepted) == 0 {
		return res, nil
	}
	if _, err := checkPeriodDates(tenant.Company, []DateOnly{conversionDate}, true); err != nil {
		return QuickBooksFixedAssetsResult{}, err
	}
	categories := map[string]string{}
	assetRecs := make([]*core.Record, 0, len(accepted))
	journalLines := make([]qbJournalLine, 0, len(accepted)+2)
	accumByAccount := map[string]int64{}
	var netBook int64
	for _, asset := range accepted {
		var categoryID string
		if catName := strings.TrimSpace(asset.row.CategoryName); catName != "" {
			if id, ok := categories[catName]; ok {
				categoryID = id
			} else {
				existing, err := findAssetCategory(txApp, tenant.Company.Id, catName)
				if err != nil {
					return res, err
				}
				if existing == nil {
					existing, err = createAssetCategory(txApp, tenant.Company.Id, catName, asset)
					if err != nil {
						return res, err
					}
				}
				categories[catName] = existing.Id
				categoryID = existing.Id
			}
		}
		pubID, err := NextSequence(txApp, quickBooksAssetSeqScope)
		if err != nil {
			return QuickBooksFixedAssetsResult{}, err
		}
		col, err := txApp.FindCollectionByNameOrId(CollectionAssets)
		if err != nil {
			return QuickBooksFixedAssetsResult{}, err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		if categoryID != "" {
			rec.Set("asset_category", categoryID)
		}
		rec.Set("asset_no", asset.assetNo)
		rec.Set("name", asset.name)
		rec.Set("description", asset.row.Description)
		rec.Set("serial_number", asset.row.SerialNumber)
		rec.Set("location", asset.row.Location)
		rec.Set("asset_account", asset.assetAcct.Id)
		if asset.accumAcct != nil {
			rec.Set("accum_depreciation_account", asset.accumAcct.Id)
		}
		if asset.expenseAcct != nil {
			rec.Set("depreciation_expense_account", asset.expenseAcct.Id)
		}
		rec.Set("acquired_date", string(asset.acquired))
		rec.Set("in_service_date", string(asset.inService))
		rec.Set("cost_cents", asset.cost)
		rec.Set("salvage_value_cents", asset.salvage)
		if asset.hasLife {
			rec.Set("useful_life_months", asset.life)
		}
		rec.Set("accumulated_depreciation_cents", asset.accum)
		rec.Set("is_active", true)
		rec.Set("status", "active")
		if err := txApp.Save(rec); err != nil {
			if conflict := documentConflict(err, "asset_no"); conflict != nil {
				return res, conflict
			}
			return res, fmt.Errorf("save asset %s: %w", asset.assetNo, err)
		}
		assetRecs = append(assetRecs, rec)
		res.CreatedIDs = append(res.CreatedIDs, pubID)
		journalLines = append(journalLines, qbJournalLine{
			account: asset.assetAcct,
			debit:   asset.cost,
			memo:    fmt.Sprintf("%s — %s cost", asset.assetNo, asset.name),
		})
		if asset.accum > 0 && asset.accumAcct != nil {
			accumByAccount[asset.accumAcct.Id] += asset.accum
		}
		netBook += asset.cost - asset.accum
	}
	accumIDs := make([]string, 0, len(accumByAccount))
	for id := range accumByAccount {
		accumIDs = append(accumIDs, id)
	}
	sortStrings(accumIDs)
	for _, id := range accumIDs {
		journalLines = append(journalLines, qbJournalLine{
			account: book.byID[id],
			credit:  accumByAccount[id],
			memo:    "Accumulated depreciation — opening balance",
		})
	}
	if netBook > 0 {
		journalLines = append(journalLines, qbJournalLine{account: obe, credit: netBook, memo: "Opening balance equity — fixed assets"})
	} else if netBook < 0 {
		journalLines = append(journalLines, qbJournalLine{account: obe, debit: -netBook, memo: "Opening balance equity — fixed assets"})
	}
	entry, _, err := postQuickBooksSubledgerJournal(txApp, tenant, conversionDate, openingFixedAssetMemo, "opening_balance", 0, false, journalLines, time.Now().UTC())
	if err != nil {
		return res, err
	}
	for _, rec := range assetRecs {
		rec.Set("opening_journal_entry", entry.Id)
		if err := txApp.Save(rec); err != nil {
			return res, fmt.Errorf("link asset opening journal: %w", err)
		}
	}
	return res, nil
}

func findAssetCategory(txApp core.App, companyID, name string) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionAssetCategories,
		"company = {:company} && name = {:name} && deleted_at = ''",
		dbx.Params{"company": companyID, "name": name},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		return nil, fmt.Errorf("lookup asset category %q: %w", name, err)
	}
	return rec, nil
}

func createAssetCategory(txApp core.App, companyID, name string, asset plannedAsset) (*core.Record, error) {
	pubID, err := NextSequence(txApp, quickBooksAssetCategorySeqScope)
	if err != nil {
		return nil, err
	}
	col, err := txApp.FindCollectionByNameOrId(CollectionAssetCategories)
	if err != nil {
		return nil, err
	}
	rec := core.NewRecord(col)
	rec.Set("public_id", pubID)
	rec.Set("company", companyID)
	rec.Set("name", name)
	rec.Set("is_active", true)
	if asset.assetAcct != nil {
		rec.Set("asset_account", asset.assetAcct.Id)
	}
	if asset.accumAcct != nil {
		rec.Set("accum_depreciation_account", asset.accumAcct.Id)
	}
	if asset.expenseAcct != nil {
		rec.Set("depreciation_expense_account", asset.expenseAcct.Id)
	}
	if asset.hasLife {
		rec.Set("default_useful_life_months", asset.life)
	}
	if err := txApp.Save(rec); err != nil {
		return nil, fmt.Errorf("create asset category %q: %w", name, err)
	}
	return rec, nil
}

func postQuickBooksSubledgerJournal(
	txApp core.App,
	tenant *access.AuthorizedTenant,
	entryDate DateOnly,
	memo string,
	sourceKind string,
	sourcePublicID int64,
	hasSource bool,
	lines []qbJournalLine,
	nowUTC time.Time,
) (*core.Record, int64, error) {
	if len(lines) < 2 {
		return nil, 0, fmt.Errorf("%w: at least 2 journal lines are required", ErrUnbalanced)
	}
	validated := make([]validatedLine, 0, len(lines))
	byID := make(map[string]*core.Record, len(lines))
	for _, line := range lines {
		if line.account == nil {
			return nil, 0, fmt.Errorf("%w: journal line is missing an account", ErrInvalidCommand)
		}
		if (line.debit > 0 && line.credit > 0) || (line.debit == 0 && line.credit == 0) || line.debit < 0 || line.credit < 0 {
			return nil, 0, fmt.Errorf("%w: journal line must have a positive amount on exactly one side", ErrInvalidCommand)
		}
		pubID, err := int64FromRecord(line.account, "public_id")
		if err != nil {
			return nil, 0, err
		}
		validated = append(validated, validatedLine{
			accountPublicID: pubID,
			debit:           Cents(line.debit),
			credit:          Cents(line.credit),
			memo:            truncateReplayText(line.memo, maxLongTextBytes),
		})
		byID[line.account.Id] = line.account
	}
	if err := ensureBalanced(validated); err != nil {
		return nil, 0, err
	}
	entryNo, err := nextJournalEntryNo(txApp, tenant.Company.Id)
	if err != nil {
		return nil, 0, err
	}
	entryPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return nil, 0, err
	}
	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return nil, 0, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPublicID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(entryDate))
	entry.Set("memo", truncateReplayText(memo, maxLongTextBytes))
	entry.Set("source_kind", sourceKind)
	if hasSource {
		entry.Set("source_public_id", sourcePublicID)
		entry.Set("has_source_public_id", true)
	}
	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		entry.Set("posted_by_user", staffID)
	}
	entry.Set("revision", int64(1))
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return nil, 0, fmt.Errorf("%w: %v", errRetryableTxRace, err)
		}
		return nil, 0, fmt.Errorf("save journal entry: %w", err)
	}
	linesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalLines)
	if err != nil {
		return nil, 0, fmt.Errorf("load %s collection: %w", CollectionJournalLines, err)
	}
	created := make([]*core.Record, 0, len(lines))
	for i, line := range lines {
		linePublicID, err := NextSequence(txApp, SequenceScopePublicJournalLines)
		if err != nil {
			return nil, 0, err
		}
		rec := core.NewRecord(linesCol)
		rec.Set("public_id", linePublicID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("journal_entry", entry.Id)
		rec.Set("account", line.account.Id)
		rec.Set("debit_cents", line.debit)
		rec.Set("credit_cents", line.credit)
		rec.Set("memo", truncateReplayText(line.memo, maxLongTextBytes))
		rec.Set("line_order", i)
		rec.Set("is_posted", true)
		rec.Set("entry_date", string(entryDate))
		if line.contact != "" {
			rec.Set("contact", line.contact)
		}
		if err := txApp.Save(rec); err != nil {
			return nil, 0, fmt.Errorf("save journal line %d: %w", i, err)
		}
		created = append(created, rec)
	}
	deltas, err := computeDeltaFromStoredLines(created, false)
	if err != nil {
		return nil, 0, err
	}
	plan, err := preflightAccountBalances(byID, deltas)
	if err != nil {
		return nil, 0, err
	}
	if err := applyAccountBalances(txApp, plan); err != nil {
		return nil, 0, err
	}
	snap := snapshotJournalEntry(entry, created, byID)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, snap); err != nil {
		return nil, 0, err
	}
	postRes := Result{EntryID: entryPublicID, EntryNo: entryNo, Revision: 1, Posted: true}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r1", auditActionPosted, tenant.Company.Id, entryPublicID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, entry, postRes, entryDate); err != nil {
		return nil, 0, err
	}
	return entry, entryPublicID, nil
}
