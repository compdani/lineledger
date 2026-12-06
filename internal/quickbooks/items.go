package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
)

// ItemRow is one normalized items-template row from ItemsImporter's template.
// Empty strings mean the source cell was absent or blank.
//
// Row is the 1-based import row used in diagnostics. Data rows start at 2 and
// completely blank rows are not counted.
//
// IsInventory is CsvParser::parseBool applied to RawIsInventory: only "1",
// "true", "yes", "y" and "t" (case-insensitive) are true. DefaultPriceCents is
// the exact cent value of RawDefaultPrice; HasDefaultPrice is false when the
// cell is blank or not numeric.
type ItemRow struct {
	Row int `json:"row"`

	SKU                       string `json:"sku,omitempty"`
	Name                      string `json:"name"`
	Description               string `json:"description,omitempty"`
	Type                      string `json:"type,omitempty"`
	ItemCategory              string `json:"item_category,omitempty"`
	IsInventory               bool   `json:"is_inventory"`
	RawIsInventory            string `json:"raw_is_inventory,omitempty"`
	IncomeAccountCode         string `json:"income_account_code,omitempty"`
	ExpenseAccountCode        string `json:"expense_account_code,omitempty"`
	InventoryAssetAccountCode string `json:"inventory_asset_account_code,omitempty"`
	COGSAccountCode           string `json:"cogs_account_code,omitempty"`
	DefaultPriceCents         int64  `json:"default_price_cents"`
	HasDefaultPrice           bool   `json:"has_default_price"`
	RawDefaultPrice           string `json:"raw_default_price,omitempty"`
	DefaultTaxCode            string `json:"default_tax_code,omitempty"`
	ReorderPoint              string `json:"reorder_point,omitempty"`
}

// ItemsFile is the parse result for one items-template CSV.
type ItemsFile struct {
	Rows []ItemRow `json:"rows"`
}

// itemsRequiredHeaders is the required column set from ItemsImporter.
var itemsRequiredHeaders = []string{"name"}

// ParseItems reads a LineLedger items template CSV: sku, name, description,
// type, item_category, is_inventory, the four account codes, default_price,
// default_tax_code and reorder_point, with name required. It mirrors
// CsvParser::parse plus the item fields ItemsImporter reads, so the header is
// case-insensitive, a leading BOM is removed, Windows-1252 cells are decoded,
// values are trimmed and empty values become "".
//
// The first non-blank line is the header. An empty input returns
// "CSV file is empty."; a header without a name column returns
// "CSV is missing required column(s): name". Rows are skipped only when every
// header-covered cell is blank. A default_price that is present but exceeds
// int64 cents is an error.
//
// Parsing stops at the normalized row shape: no tenant lookups, account or tax
// code resolution, category creation, or writes happen here.
func ParseItems(r io.Reader) (ItemsFile, error) {
	return ParseItemsWithLimit(r, 0)
}

func ParseItemsWithLimit(r io.Reader, limit int) (ItemsFile, error) {
	items := ItemsFile{Rows: make([]ItemRow, 0)}
	err := readItemListCSV(r, limit, func(cells []string, columns map[string]int, number int) error {
		row, err := parseItemRow(cells, columns, number)
		if err == nil {
			items.Rows = append(items.Rows, row)
		}
		return err
	})
	return items, err
}

type ItemCategoryRow struct {
	Row        int
	Name       string
	ParentName string
	Active     bool
}

func ParseItemCategories(r io.Reader, limit int) ([]ItemCategoryRow, error) {
	rows := make([]ItemCategoryRow, 0)
	err := readItemListCSV(r, limit, func(cells []string, columns map[string]int, number int) error {
		active := cell(cells, columns, "is_active")
		rows = append(rows, ItemCategoryRow{
			Row: number, Name: cell(cells, columns, "name"), ParentName: cell(cells, columns, "parent_name"),
			Active: active == "" || itemCSVBool(active),
		})
		return nil
	})
	return rows, err
}

func readItemListCSV(r io.Reader, limit int, visit func([]string, map[string]int, int) error) error {
	if r == nil {
		return errors.New("quickbooks: parse items: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return errors.New("CSV file is empty.")
	}
	if err != nil {
		return fmt.Errorf("quickbooks: read items CSV: %w", err)
	}

	headers := make([]string, len(header))
	columns := make(map[string]int, len(header))
	for i, value := range header {
		// CsvParser lowercases and trims headers; normalizeCell additionally
		// strips a BOM and decodes Windows-1252, as the other parsers do.
		key := strings.ToLower(normalizeCell(value))
		headers[i] = key
		if key == "" {
			continue
		}
		// CsvParser's per-row assignment makes the last duplicate header win.
		columns[key] = i
	}

	missing := make([]string, 0, len(itemsRequiredHeaders))
	for _, required := range itemsRequiredHeaders {
		if !containsHeader(headers, required) {
			missing = append(missing, required)
		}
	}
	if len(missing) > 0 {
		return errors.New("CSV is missing required column(s): " + strings.Join(missing, ", "))
	}

	count := 0

	for {
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("quickbooks: read items CSV: %w", err)
		}

		// CsvParser keeps a row when any cell mapped to a header is non-blank;
		// cells past the header do not count.
		if !itemsRowHasValue(cells, len(headers)) {
			continue
		}

		if limit > 0 && count == limit {
			return fmt.Errorf("CSV exceeds the maximum of %d rows.", limit)
		}
		count++
		if err := visit(cells, columns, count+1); err != nil {
			return err
		}
	}

	return nil
}

func containsHeader(headers []string, wanted string) bool {
	for _, header := range headers {
		if header == wanted {
			return true
		}
	}
	return false
}

func itemsRowHasValue(cells []string, headerCount int) bool {
	for i := 0; i < headerCount && i < len(cells); i++ {
		if trimCell(cells[i]) != "" {
			return true
		}
	}
	return false
}

func parseItemRow(cells []string, columns map[string]int, rowNumber int) (ItemRow, error) {
	row := ItemRow{
		Row:                       rowNumber,
		SKU:                       cell(cells, columns, "sku"),
		Name:                      cell(cells, columns, "name"),
		Description:               cell(cells, columns, "description"),
		Type:                      cell(cells, columns, "type"),
		ItemCategory:              cell(cells, columns, "item_category"),
		RawIsInventory:            cell(cells, columns, "is_inventory"),
		IncomeAccountCode:         cell(cells, columns, "income_account_code"),
		ExpenseAccountCode:        cell(cells, columns, "expense_account_code"),
		InventoryAssetAccountCode: cell(cells, columns, "inventory_asset_account_code"),
		COGSAccountCode:           cell(cells, columns, "cogs_account_code"),
		RawDefaultPrice:           cell(cells, columns, "default_price"),
		DefaultTaxCode:            cell(cells, columns, "default_tax_code"),
		ReorderPoint:              cell(cells, columns, "reorder_point"),
	}

	// CsvParser::parseBool: case-insensitive list membership.
	row.IsInventory = itemCSVBool(row.RawIsInventory)

	// CsvParser::parseCents returns null for a blank or non-numeric value; a
	// valid value becomes exact cents. parseJournalCents also reports overflow,
	// which parseCents would instead have wrapped through a float cast.
	if row.RawDefaultPrice != "" {
		cents, status := parseJournalCents(row.RawDefaultPrice)
		switch status {
		case journalCentsOK:
			row.DefaultPriceCents = cents
			row.HasDefaultPrice = true
		case journalCentsOverflow:
			return ItemRow{}, fmt.Errorf("quickbooks: items row %d: default_price %q exceeds int64 cents", rowNumber, row.RawDefaultPrice)
		}
	}

	return row, nil
}

func itemCSVBool(value string) bool {
	switch strings.ToLower(value) {
	case "1", "true", "yes", "y", "t":
		return true
	default:
		return false
	}
}
