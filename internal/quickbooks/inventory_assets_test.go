package quickbooks

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseInventoryOpeningFixture(t *testing.T) {
	file := fixture(t, "opening-balance/inventory-opening.csv")

	got, err := ParseInventoryOpening(file)
	if err != nil {
		t.Fatalf("ParseInventoryOpening: %v", err)
	}

	want := []InventoryOpeningRow{
		{
			Row:           2,
			SKU:           "BOX-100",
			QtyOnHand:     "25",
			UnitCostCents: 1250,
			HasUnitCost:   true,
			RawUnitCost:   "12.50",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseInventoryOpeningTemplate(t *testing.T) {
	input := " SKU , Qty_On_Hand , Unit_Cost \n" +
		`WIDGET-001,50,12.50` + "\n" +
		`GADGET-002,12,"$85.00"` + "\n"

	got, err := ParseInventoryOpening(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseInventoryOpening: %v", err)
	}

	want := []InventoryOpeningRow{
		{
			Row:           2,
			SKU:           "WIDGET-001",
			QtyOnHand:     "50",
			UnitCostCents: 1250,
			HasUnitCost:   true,
			RawUnitCost:   "12.50",
		},
		{
			Row:           3,
			SKU:           "GADGET-002",
			QtyOnHand:     "12",
			UnitCostCents: 8500,
			HasUnitCost:   true,
			RawUnitCost:   "$85.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseInventoryOpeningUnitCost(t *testing.T) {
	t.Run("blank is not a unit cost", func(t *testing.T) {
		got, err := ParseInventoryOpening(strings.NewReader("sku,qty_on_hand,unit_cost\nBOX-100,25,\n"))
		if err != nil {
			t.Fatalf("ParseInventoryOpening: %v", err)
		}
		row := got.Rows[0]
		if row.HasUnitCost || row.UnitCostCents != 0 {
			t.Fatalf("row = %#v", row)
		}
		if row.RawUnitCost != "" {
			t.Fatalf("raw = %q, want empty", row.RawUnitCost)
		}
	})

	t.Run("invalid is not a unit cost", func(t *testing.T) {
		got, err := ParseInventoryOpening(strings.NewReader("sku,qty_on_hand,unit_cost\nBOX-100,25,abc\n"))
		if err != nil {
			t.Fatalf("ParseInventoryOpening: %v", err)
		}
		row := got.Rows[0]
		if row.HasUnitCost || row.UnitCostCents != 0 {
			t.Fatalf("row = %#v", row)
		}
		if row.RawUnitCost != "abc" {
			t.Fatalf("raw = %q, want abc", row.RawUnitCost)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		_, err := ParseInventoryOpening(strings.NewReader("sku,qty_on_hand,unit_cost\nBOX-100,25,99999999999999999999\n"))
		if err == nil {
			t.Fatal("error = nil, want overflow error")
		}
		if !strings.Contains(err.Error(), "unit_cost") || !strings.Contains(err.Error(), "exceeds int64 cents") {
			t.Fatalf("err = %q", err)
		}
	})
}

func TestParseInventoryOpeningMissingRequiredHeaders(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "one missing",
			input: "sku,qty_on_hand\nBOX-100,25\n",
			want:  "CSV is missing required column(s): unit_cost",
		},
		{
			name:  "several missing in required order",
			input: "sku\nBOX-100\n",
			want:  "CSV is missing required column(s): qty_on_hand, unit_cost",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseInventoryOpening(strings.NewReader(tt.input))
			if err == nil {
				t.Fatal("error = nil, want missing-column error")
			}
			if err.Error() != tt.want {
				t.Fatalf("err = %q, want %q", err, tt.want)
			}
		})
	}
}

func TestParseInventoryOpeningEmptyFile(t *testing.T) {
	_, err := ParseInventoryOpening(strings.NewReader(""))
	if err == nil {
		t.Fatal("error = nil, want empty-file error")
	}
	if err.Error() != "CSV file is empty." {
		t.Fatalf("err = %q", err)
	}
}

func TestParseInventoryOpeningBOMAndWindows1252(t *testing.T) {
	// 0xE9 is é in Windows-1252, which is not valid UTF-8 on its own.
	input := "\uFEFFsku,qty_on_hand,unit_cost\n" +
		"BOX-\xe9,25,12.50\n"

	got, err := ParseInventoryOpening(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseInventoryOpening: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(got.Rows))
	}

	row := got.Rows[0]
	if row.SKU != "BOX-é" || row.QtyOnHand != "25" || row.UnitCostCents != 1250 || !row.HasUnitCost {
		t.Fatalf("row = %#v", row)
	}
}

func TestParseInventoryOpeningSkipsBlankRows(t *testing.T) {
	input := "sku,qty_on_hand,unit_cost\n" +
		"\n" +
		"A,1,1.00\n" +
		",,\n" +
		"   ,   ,   \n" +
		"B,2,2.00\n"

	got, err := ParseInventoryOpening(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseInventoryOpening: %v", err)
	}

	want := []InventoryOpeningRow{
		{Row: 2, SKU: "A", QtyOnHand: "1", UnitCostCents: 100, HasUnitCost: true, RawUnitCost: "1.00"},
		{Row: 3, SKU: "B", QtyOnHand: "2", UnitCostCents: 200, HasUnitCost: true, RawUnitCost: "2.00"},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseInventoryOpeningNilReader(t *testing.T) {
	if _, err := ParseInventoryOpening(nil); err == nil {
		t.Fatal("ParseInventoryOpening(nil) error = nil, want error")
	}
}

func TestParseFixedAssetsFixture(t *testing.T) {
	file := fixture(t, "opening-balance/fixed-assets.csv")

	got, err := ParseFixedAssets(file)
	if err != nil {
		t.Fatalf("ParseFixedAssets: %v", err)
	}

	want := []FixedAssetRow{
		{
			Row:                            2,
			AssetNo:                        "FA-100",
			Name:                           "Delivery Van",
			CategoryName:                   "Vehicles",
			AssetAccountCode:               "1500",
			AccumDepreciationAccountCode:   "1510",
			DepreciationExpenseAccountCode: "6900",
			AcquiredDate:                   "2024-04-01",
			InServiceDate:                  "2024-04-01",
			CostCents:                      2800000,
			HasCost:                        true,
			RawCost:                        "28000.00",
			SalvageValueCents:              400000,
			HasSalvageValue:                true,
			RawSalvageValue:                "4000.00",
			UsefulLifeMonths:               "60",
			AccumulatedDepreciationCents:   700000,
			HasAccumulatedDepreciation:     true,
			RawAccumulatedDepreciation:     "7000.00",
			SerialNumber:                   "VIN-ORACLE-100",
			Location:                       "Main yard",
			Description:                    "Synthetic delivery van",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseFixedAssetsRequiredColumnsOnly(t *testing.T) {
	input := "ASSET_NO,NAME,ASSET_ACCOUNT_CODE,ACQUIRED_DATE,COST\n" +
		"FA-001,Delivery Truck,1500,2024-01-15,\"45,000.00\"\n"

	got, err := ParseFixedAssets(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseFixedAssets: %v", err)
	}

	want := []FixedAssetRow{
		{
			Row:              2,
			AssetNo:          "FA-001",
			Name:             "Delivery Truck",
			AssetAccountCode: "1500",
			AcquiredDate:     "2024-01-15",
			CostCents:        4500000,
			HasCost:          true,
			RawCost:          "45,000.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseFixedAssetsOptionalAmounts(t *testing.T) {
	t.Run("blank and invalid are not amounts", func(t *testing.T) {
		input := "asset_no,name,asset_account_code,acquired_date,cost,salvage_value,accumulated_depreciation_to_date\n" +
			"FA-001,Truck,1500,2024-01-15,1000.00,abc,\n"

		got, err := ParseFixedAssets(strings.NewReader(input))
		if err != nil {
			t.Fatalf("ParseFixedAssets: %v", err)
		}

		row := got.Rows[0]
		if row.HasSalvageValue || row.SalvageValueCents != 0 || row.RawSalvageValue != "abc" {
			t.Fatalf("salvage = %#v", row)
		}
		if row.HasAccumulatedDepreciation || row.AccumulatedDepreciationCents != 0 || row.RawAccumulatedDepreciation != "" {
			t.Fatalf("accumulated depreciation = %#v", row)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		tests := []struct {
			name   string
			header string
			value  string
			field  string
		}{
			{
				name:   "cost",
				header: "asset_no,name,asset_account_code,acquired_date,cost",
				value:  "FA-001,Truck,1500,2024-01-15,99999999999999999999",
				field:  "cost",
			},
			{
				name:   "salvage value",
				header: "asset_no,name,asset_account_code,acquired_date,cost,salvage_value",
				value:  "FA-001,Truck,1500,2024-01-15,1.00,99999999999999999999",
				field:  "salvage_value",
			},
			{
				name:   "accumulated depreciation",
				header: "asset_no,name,asset_account_code,acquired_date,cost,accumulated_depreciation_to_date",
				value:  "FA-001,Truck,1500,2024-01-15,1.00,99999999999999999999",
				field:  "accumulated_depreciation_to_date",
			},
		}

		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				_, err := ParseFixedAssets(strings.NewReader(tt.header + "\n" + tt.value + "\n"))
				if err == nil {
					t.Fatal("error = nil, want overflow error")
				}
				if !strings.Contains(err.Error(), tt.field) || !strings.Contains(err.Error(), "exceeds int64 cents") {
					t.Fatalf("err = %q", err)
				}
			})
		}
	})
}

func TestParseFixedAssetsMissingRequiredHeaders(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "one missing",
			input: "asset_no,name,asset_account_code,acquired_date\nFA-001,Truck,1500,2024-01-15\n",
			want:  "CSV is missing required column(s): cost",
		},
		{
			name:  "several missing in required order",
			input: "asset_no,cost\nFA-001,1.00\n",
			want:  "CSV is missing required column(s): name, asset_account_code, acquired_date",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseFixedAssets(strings.NewReader(tt.input))
			if err == nil {
				t.Fatal("error = nil, want missing-column error")
			}
			if err.Error() != tt.want {
				t.Fatalf("err = %q, want %q", err, tt.want)
			}
		})
	}
}

func TestParseFixedAssetsEmptyFile(t *testing.T) {
	_, err := ParseFixedAssets(strings.NewReader(""))
	if err == nil {
		t.Fatal("error = nil, want empty-file error")
	}
	if err.Error() != "CSV file is empty." {
		t.Fatalf("err = %q", err)
	}
}

func TestParseFixedAssetsBOMAndWindows1252(t *testing.T) {
	// 0xE9 is é in Windows-1252, which is not valid UTF-8 on its own.
	input := "\uFEFFasset_no,name,asset_account_code,acquired_date,cost,location\n" +
		"FA-001,D\xe9livery Van,1500,2024-01-15,1000.00,Montr\xe9al\n"

	got, err := ParseFixedAssets(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseFixedAssets: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(got.Rows))
	}

	row := got.Rows[0]
	if row.Name != "Délivery Van" || row.Location != "Montréal" {
		t.Fatalf("row = %#v", row)
	}
	if row.CostCents != 100000 || !row.HasCost {
		t.Fatalf("row = %#v", row)
	}
}

func TestParseFixedAssetsSkipsBlankRows(t *testing.T) {
	input := "asset_no,name,asset_account_code,acquired_date,cost\n" +
		"\n" +
		"FA-001,Truck,1500,2024-01-15,1000.00\n" +
		",,,,\n" +
		"   ,   ,   ,   ,   \n" +
		"FA-002,Van,1500,2024-02-15,2000.00\n"

	got, err := ParseFixedAssets(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseFixedAssets: %v", err)
	}

	want := []FixedAssetRow{
		{
			Row:              2,
			AssetNo:          "FA-001",
			Name:             "Truck",
			AssetAccountCode: "1500",
			AcquiredDate:     "2024-01-15",
			CostCents:        100000,
			HasCost:          true,
			RawCost:          "1000.00",
		},
		{
			Row:              3,
			AssetNo:          "FA-002",
			Name:             "Van",
			AssetAccountCode: "1500",
			AcquiredDate:     "2024-02-15",
			CostCents:        200000,
			HasCost:          true,
			RawCost:          "2000.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseFixedAssetsNilReader(t *testing.T) {
	if _, err := ParseFixedAssets(nil); err == nil {
		t.Fatal("ParseFixedAssets(nil) error = nil, want error")
	}
}
