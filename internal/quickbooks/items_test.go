package quickbooks

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseItemsOpeningBalanceFixture(t *testing.T) {
	file := fixture(t, "opening-balance/items.csv")

	got, err := ParseItems(file)
	if err != nil {
		t.Fatalf("ParseItems: %v", err)
	}

	want := []ItemRow{
		{
			Row:                       2,
			SKU:                       "BOX-100",
			Name:                      "Shipping Boxes",
			IsInventory:               true,
			RawIsInventory:            "yes",
			IncomeAccountCode:         "4000",
			InventoryAssetAccountCode: "1400",
			COGSAccountCode:           "5000",
			DefaultPriceCents:         1250,
			HasDefaultPrice:           true,
			RawDefaultPrice:           "12.50",
		},
		{
			Row:               3,
			SKU:               "SVC-100",
			Name:              "Setup Service",
			IsInventory:       false,
			RawIsInventory:    "no",
			IncomeAccountCode: "4100",
			DefaultPriceCents: 15000,
			HasDefaultPrice:   true,
			RawDefaultPrice:   "150.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseItemsTemplateExampleRows(t *testing.T) {
	input := "sku,name,description,type,item_category,is_inventory," +
		"income_account_code,expense_account_code,inventory_asset_account_code,cogs_account_code," +
		"default_price,default_tax_code,reorder_point\n" +
		`WIDGET-001,Widget,"Standard widget",inventory,Hardware,yes,4000,,1400,5000,49.99,GST,10` + "\n" +
		`SVC-CONSULT,"Consulting hour","Hourly consulting",service,Services,no,4100,,,,150.00,,` + "\n"

	got, err := ParseItems(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseItems: %v", err)
	}

	want := []ItemRow{
		{
			Row:                       2,
			SKU:                       "WIDGET-001",
			Name:                      "Widget",
			Description:               "Standard widget",
			Type:                      "inventory",
			ItemCategory:              "Hardware",
			IsInventory:               true,
			RawIsInventory:            "yes",
			IncomeAccountCode:         "4000",
			InventoryAssetAccountCode: "1400",
			COGSAccountCode:           "5000",
			DefaultPriceCents:         4999,
			HasDefaultPrice:           true,
			RawDefaultPrice:           "49.99",
			DefaultTaxCode:            "GST",
			ReorderPoint:              "10",
		},
		{
			Row:               3,
			SKU:               "SVC-CONSULT",
			Name:              "Consulting hour",
			Description:       "Hourly consulting",
			Type:              "service",
			ItemCategory:      "Services",
			IsInventory:       false,
			RawIsInventory:    "no",
			IncomeAccountCode: "4100",
			DefaultPriceCents: 15000,
			HasDefaultPrice:   true,
			RawDefaultPrice:   "150.00",
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseItemsBooleanVariants(t *testing.T) {
	tests := []struct {
		raw  string
		want bool
	}{
		{"1", true},
		{"true", true},
		{"TRUE", true},
		{"yes", true},
		{" Yes ", true},
		{"y", true},
		{"T", true},
		{"0", false},
		{"false", false},
		{"no", false},
		{"n", false},
		{"f", false},
		{"", false},
		{"inventory", false},
	}

	var input strings.Builder
	input.WriteString("name,is_inventory\n")
	for i, tt := range tests {
		input.WriteString("Item ")
		input.WriteString(string(rune('A' + i)))
		input.WriteString(",")
		input.WriteString(tt.raw)
		input.WriteString("\n")
	}

	got, err := ParseItems(strings.NewReader(input.String()))
	if err != nil {
		t.Fatalf("ParseItems: %v", err)
	}
	if len(got.Rows) != len(tests) {
		t.Fatalf("rows = %d, want %d", len(got.Rows), len(tests))
	}

	for i, tt := range tests {
		if got.Rows[i].IsInventory != tt.want {
			t.Errorf("row %d raw %q: IsInventory = %v, want %v", got.Rows[i].Row, tt.raw, got.Rows[i].IsInventory, tt.want)
		}
		if got.Rows[i].RawIsInventory != strings.TrimSpace(tt.raw) {
			t.Errorf("row %d: RawIsInventory = %q, want %q", got.Rows[i].Row, got.Rows[i].RawIsInventory, strings.TrimSpace(tt.raw))
		}
	}
}

func TestParseItemsMissingNameHeader(t *testing.T) {
	_, err := ParseItems(strings.NewReader("sku,description\nSKU-1,Thing\n"))
	if err == nil {
		t.Fatal("error = nil, want missing-column error")
	}
	if err.Error() != "CSV is missing required column(s): name" {
		t.Fatalf("err = %q", err)
	}
}

func TestParseItemsEmptyFile(t *testing.T) {
	_, err := ParseItems(strings.NewReader(""))
	if err == nil {
		t.Fatal("error = nil, want empty-file error")
	}
	if err.Error() != "CSV file is empty." {
		t.Fatalf("err = %q", err)
	}
}

func TestParseItemsBOMAndWindows1252(t *testing.T) {
	// 0xE9 is é in Windows-1252, which is not valid UTF-8 on its own.
	input := "\uFEFFsku,name,description\n" +
		"SKU-1,Caf\xe9 Cr\xe8me,Cr\xe8me br\xfbl\xe9e\n"

	got, err := ParseItems(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseItems: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(got.Rows))
	}

	row := got.Rows[0]
	if row.SKU != "SKU-1" || row.Name != "Café Crème" || row.Description != "Crème brûlée" {
		t.Fatalf("row = %#v", row)
	}
}

func TestParseItemsSkipsBlankRows(t *testing.T) {
	input := "sku,name\n" +
		"\n" +
		"A,First\n" +
		",,\n" +
		"   ,   \n" +
		"B,Second\n"

	got, err := ParseItems(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseItems: %v", err)
	}

	want := []ItemRow{
		{Row: 2, SKU: "A", Name: "First"},
		{Row: 3, SKU: "B", Name: "Second"},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseItemsDefaultPrice(t *testing.T) {
	t.Run("invalid is not a default price", func(t *testing.T) {
		got, err := ParseItems(strings.NewReader("name,default_price\nWidget,abc\n"))
		if err != nil {
			t.Fatalf("ParseItems: %v", err)
		}
		row := got.Rows[0]
		if row.HasDefaultPrice || row.DefaultPriceCents != 0 {
			t.Fatalf("row = %#v", row)
		}
		if row.RawDefaultPrice != "abc" {
			t.Fatalf("raw = %q, want abc", row.RawDefaultPrice)
		}
	})

	t.Run("currency formatting", func(t *testing.T) {
		got, err := ParseItems(strings.NewReader("name,default_price\nWidget,\"$1,234.56\"\n"))
		if err != nil {
			t.Fatalf("ParseItems: %v", err)
		}
		row := got.Rows[0]
		if !row.HasDefaultPrice || row.DefaultPriceCents != 123456 {
			t.Fatalf("row = %#v", row)
		}
	})

	t.Run("overflow", func(t *testing.T) {
		_, err := ParseItems(strings.NewReader("name,default_price\nWidget,99999999999999999999\n"))
		if err == nil {
			t.Fatal("error = nil, want overflow error")
		}
		if !strings.Contains(err.Error(), "exceeds int64 cents") {
			t.Fatalf("err = %q", err)
		}
	})
}

func TestParseItemsOptionalColumnsMayBeAbsent(t *testing.T) {
	got, err := ParseItems(strings.NewReader("NAME\nWidget\n"))
	if err != nil {
		t.Fatalf("ParseItems: %v", err)
	}

	want := []ItemRow{{Row: 2, Name: "Widget"}}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseItemsNilReader(t *testing.T) {
	if _, err := ParseItems(nil); err == nil {
		t.Fatal("ParseItems(nil) error = nil, want error")
	}
}
