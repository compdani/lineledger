package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
)

// InventoryOpeningRow is one normalized inventory-opening row from
// InventoryOpeningBalanceImporter's template. Empty strings mean the source
// cell was absent or blank.
//
// Row is the 1-based import row used in diagnostics. Data rows start at 2 and
// completely blank rows are not counted.
//
// QtyOnHand stays the trimmed source text so downstream fixed-point decimal
// validation sees exactly what the importer saw. UnitCostCents is the exact
// cent value of RawUnitCost; HasUnitCost is false when the cell is blank or not
// numeric.
type InventoryOpeningRow struct {
	Row int `json:"row"`

	SKU           string `json:"sku"`
	QtyOnHand     string `json:"qty_on_hand"`
	UnitCostCents int64  `json:"unit_cost_cents"`
	HasUnitCost   bool   `json:"has_unit_cost"`
	RawUnitCost   string `json:"raw_unit_cost,omitempty"`
}

// InventoryOpeningFile is the parse result for one inventory-opening CSV.
type InventoryOpeningFile struct {
	Rows []InventoryOpeningRow `json:"rows"`
}

// inventoryOpeningRequiredHeaders is the required column set from
// InventoryOpeningBalanceImporter.
var inventoryOpeningRequiredHeaders = []string{"sku", "qty_on_hand", "unit_cost"}

// ParseInventoryOpening reads a LineLedger inventory-opening template CSV: sku,
// qty_on_hand and unit_cost, all required. It mirrors CsvParser::parse plus the
// fields InventoryOpeningBalanceImporter reads, so the header is
// case-insensitive, a leading BOM is removed, Windows-1252 cells are decoded,
// values are trimmed and empty values become "".
//
// The first record is the header. An empty input returns
// "CSV file is empty."; a header missing required columns returns
// "CSV is missing required column(s): ...". Rows are skipped only when every
// header-covered cell is blank. A unit_cost that is present but exceeds int64
// cents is an error.
//
// Parsing stops at the normalized row shape: no SKU lookups, inventory-tracking
// checks, StockAdjustment creation, or writes happen here.
func ParseInventoryOpening(r io.Reader) (InventoryOpeningFile, error) {
	if r == nil {
		return InventoryOpeningFile{}, errors.New("quickbooks: parse inventory opening: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	headers, columns, err := readInventoryAssetsHeader(reader, inventoryOpeningRequiredHeaders, "inventory opening")
	if err != nil {
		return InventoryOpeningFile{}, err
	}

	file := InventoryOpeningFile{Rows: make([]InventoryOpeningRow, 0)}

	for {
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return InventoryOpeningFile{}, fmt.Errorf("quickbooks: read inventory opening CSV: %w", err)
		}

		// CsvParser keeps a row when any cell mapped to a header is non-blank;
		// cells past the header do not count.
		if !itemsRowHasValue(cells, len(headers)) {
			continue
		}

		row := InventoryOpeningRow{
			Row:         len(file.Rows) + 2,
			SKU:         cell(cells, columns, "sku"),
			QtyOnHand:   cell(cells, columns, "qty_on_hand"),
			RawUnitCost: cell(cells, columns, "unit_cost"),
		}

		cents, hasCents, err := inventoryAssetsCents(row.RawUnitCost, "unit_cost", "inventory opening", row.Row)
		if err != nil {
			return InventoryOpeningFile{}, err
		}
		row.UnitCostCents = cents
		row.HasUnitCost = hasCents

		file.Rows = append(file.Rows, row)
	}

	return file, nil
}

// FixedAssetRow is one normalized fixed-asset row from FixedAssetsImporter's
// template. Empty strings mean the source cell was absent or blank.
//
// Row is the 1-based import row used in diagnostics. Data rows start at 2 and
// completely blank rows are not counted.
//
// CostCents, SalvageValueCents and AccumulatedDepreciationCents are the exact
// cent values of RawCost, RawSalvageValue and RawAccumulatedDepreciation. Each
// Has field is false when its cell is blank or not numeric. UsefulLifeMonths
// stays the trimmed source text for the importer's integer cast.
type FixedAssetRow struct {
	Row int `json:"row"`

	AssetNo                        string `json:"asset_no"`
	Name                           string `json:"name"`
	CategoryName                   string `json:"category_name,omitempty"`
	AssetAccountCode               string `json:"asset_account_code"`
	AccumDepreciationAccountCode   string `json:"accum_depreciation_account_code,omitempty"`
	DepreciationExpenseAccountCode string `json:"depreciation_expense_account_code,omitempty"`
	AcquiredDate                   string `json:"acquired_date"`
	InServiceDate                  string `json:"in_service_date,omitempty"`

	CostCents int64  `json:"cost_cents"`
	HasCost   bool   `json:"has_cost"`
	RawCost   string `json:"raw_cost,omitempty"`

	SalvageValueCents int64  `json:"salvage_value_cents"`
	HasSalvageValue   bool   `json:"has_salvage_value"`
	RawSalvageValue   string `json:"raw_salvage_value,omitempty"`

	UsefulLifeMonths string `json:"useful_life_months,omitempty"`

	AccumulatedDepreciationCents int64  `json:"accumulated_depreciation_cents"`
	HasAccumulatedDepreciation   bool   `json:"has_accumulated_depreciation"`
	RawAccumulatedDepreciation   string `json:"raw_accumulated_depreciation,omitempty"`

	SerialNumber string `json:"serial_number,omitempty"`
	Location     string `json:"location,omitempty"`
	Description  string `json:"description,omitempty"`
}

// FixedAssetsFile is the parse result for one fixed-assets CSV.
type FixedAssetsFile struct {
	Rows []FixedAssetRow `json:"rows"`
}

// fixedAssetsRequiredHeaders is the required column set from
// FixedAssetsImporter's parser call.
var fixedAssetsRequiredHeaders = []string{"asset_no", "name", "asset_account_code", "acquired_date", "cost"}

// ParseFixedAssets reads a LineLedger fixed-assets template CSV: the five
// required columns from FixedAssetsImporter plus its optional category, account,
// date, value and description columns. It mirrors CsvParser::parse, so the
// header is case-insensitive, a leading BOM is removed, Windows-1252 cells are
// decoded, values are trimmed and empty values become "".
//
// The first record is the header. An empty input returns
// "CSV file is empty."; a header missing required columns returns
// "CSV is missing required column(s): ...". Rows are skipped only when every
// header-covered cell is blank. A cost, salvage_value or
// accumulated_depreciation_to_date that is present but exceeds int64 cents is an
// error.
//
// Parsing stops at the normalized row shape: no account lookups, category
// upserts, Asset creation, journal building, or writes happen here.
func ParseFixedAssets(r io.Reader) (FixedAssetsFile, error) {
	if r == nil {
		return FixedAssetsFile{}, errors.New("quickbooks: parse fixed assets: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	headers, columns, err := readInventoryAssetsHeader(reader, fixedAssetsRequiredHeaders, "fixed assets")
	if err != nil {
		return FixedAssetsFile{}, err
	}

	file := FixedAssetsFile{Rows: make([]FixedAssetRow, 0)}

	for {
		cells, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return FixedAssetsFile{}, fmt.Errorf("quickbooks: read fixed assets CSV: %w", err)
		}

		// CsvParser keeps a row when any cell mapped to a header is non-blank;
		// cells past the header do not count.
		if !itemsRowHasValue(cells, len(headers)) {
			continue
		}

		rowNumber := len(file.Rows) + 2
		row := FixedAssetRow{
			Row:                            rowNumber,
			AssetNo:                        cell(cells, columns, "asset_no"),
			Name:                           cell(cells, columns, "name"),
			CategoryName:                   cell(cells, columns, "category_name"),
			AssetAccountCode:               cell(cells, columns, "asset_account_code"),
			AccumDepreciationAccountCode:   cell(cells, columns, "accum_depreciation_account_code"),
			DepreciationExpenseAccountCode: cell(cells, columns, "depreciation_expense_account_code"),
			AcquiredDate:                   cell(cells, columns, "acquired_date"),
			InServiceDate:                  cell(cells, columns, "in_service_date"),
			RawCost:                        cell(cells, columns, "cost"),
			RawSalvageValue:                cell(cells, columns, "salvage_value"),
			UsefulLifeMonths:               cell(cells, columns, "useful_life_months"),
			RawAccumulatedDepreciation:     cell(cells, columns, "accumulated_depreciation_to_date"),
			SerialNumber:                   cell(cells, columns, "serial_number"),
			Location:                       cell(cells, columns, "location"),
			Description:                    cell(cells, columns, "description"),
		}

		row.CostCents, row.HasCost, err = inventoryAssetsCents(row.RawCost, "cost", "fixed assets", rowNumber)
		if err != nil {
			return FixedAssetsFile{}, err
		}
		row.SalvageValueCents, row.HasSalvageValue, err = inventoryAssetsCents(row.RawSalvageValue, "salvage_value", "fixed assets", rowNumber)
		if err != nil {
			return FixedAssetsFile{}, err
		}
		row.AccumulatedDepreciationCents, row.HasAccumulatedDepreciation, err = inventoryAssetsCents(
			row.RawAccumulatedDepreciation,
			"accumulated_depreciation_to_date",
			"fixed assets",
			rowNumber,
		)
		if err != nil {
			return FixedAssetsFile{}, err
		}

		file.Rows = append(file.Rows, row)
	}

	return file, nil
}

// readInventoryAssetsHeader applies the CsvParser::parse header rules: the first
// record is the header, names are lower-cased and trimmed, and a later
// duplicate header replaces an earlier one. An empty input is the file-level
// "CSV file is empty." error; missing required columns are reported in the
// required list's order.
func readInventoryAssetsHeader(reader *csv.Reader, required []string, label string) ([]string, map[string]int, error) {
	header, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, nil, errors.New("CSV file is empty.")
	}
	if err != nil {
		return nil, nil, fmt.Errorf("quickbooks: read %s CSV: %w", label, err)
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

	missing := make([]string, 0, len(required))
	for _, wanted := range required {
		if !containsHeader(headers, wanted) {
			missing = append(missing, wanted)
		}
	}
	if len(missing) > 0 {
		return nil, nil, errors.New("CSV is missing required column(s): " + strings.Join(missing, ", "))
	}

	return headers, columns, nil
}

// inventoryAssetsCents mirrors CsvParser::parseCents for an optional money
// cell: a blank or non-numeric value is not a cent amount and the raw text is
// kept for the importer to reject. Unlike PHP's float cast, a value that does
// not fit in int64 cents is an error.
func inventoryAssetsCents(raw, field, label string, rowNumber int) (int64, bool, error) {
	if raw == "" {
		return 0, false, nil
	}

	cents, status := parseJournalCents(raw)
	switch status {
	case journalCentsOK:
		return cents, true, nil
	case journalCentsOverflow:
		return 0, false, fmt.Errorf(
			"quickbooks: %s row %d: %s %q exceeds int64 cents",
			label, rowNumber, field, raw,
		)
	default:
		return 0, false, nil
	}
}
