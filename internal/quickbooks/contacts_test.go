package quickbooks

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestParseCustomersOracleFixtures(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []ContactRow
	}{
		{
			name: "opening-balance",
			file: "opening-balance/customers.csv",
			want: []ContactRow{
				{
					Row:            2,
					DisplayName:    "Maple Ridge Bakery",
					CompanyName:    "Maple Ridge Bakery",
					Email:          "orders@mapleridge.example",
					Phone:          "403-555-0100",
					TaxNumber:      "BN-1001",
					BillingLine1:   "88 Cedar Street",
					BillingLine2:   "Vancouver BC",
					BillingCountry: "CA",
					IsActive:       true,
				},
				{
					Row:            3,
					DisplayName:    "Nordic Fixtures Inc.",
					CompanyName:    "Nordic Fixtures Inc.",
					Email:          "accounts@nordic.example",
					Phone:          "204-555-0102",
					TaxNumber:      "BN-1002",
					BillingLine1:   "14 Granite Way",
					BillingLine2:   "Calgary AB",
					BillingCountry: "CA",
					IsActive:       true,
				},
				{
					Row:            4,
					DisplayName:    "Atlas Equipment Rental",
					CompanyName:    "Atlas Equipment Rental",
					Phone:          "204-555-0199",
					TaxNumber:      "BN-1003",
					BillingLine1:   "75 King Edward Street",
					BillingLine2:   "Winnipeg MB",
					BillingCountry: "CA",
					IsActive:       true,
				},
				{
					Row:            5,
					DisplayName:    "Legacy Hardware",
					CompanyName:    "Legacy Hardware",
					Phone:          "902-555-0110",
					TaxNumber:      "BN-1004",
					BillingLine1:   "2 Retired Road",
					BillingLine2:   "Halifax NS",
					BillingCountry: "CA",
					IsActive:       false,
				},
			},
		},
		{
			name: "full-history-reconstruction",
			file: "full-history-reconstruction/customers.csv",
			want: []ContactRow{
				{
					Row:            2,
					DisplayName:    "Cedar Ridge Studio",
					CompanyName:    "Cedar Ridge Studio",
					Email:          "billing@cedarridge.example",
					Phone:          "403-555-0110",
					TaxNumber:      "BN-4101",
					BillingLine1:   "12 Pine Avenue",
					BillingLine2:   "Calgary AB",
					BillingCountry: "CA",
					IsActive:       true,
				},
				{
					Row:            3,
					DisplayName:    "Harbourline Consulting",
					CompanyName:    "Harbourline Consulting",
					Email:          "accounts@harbourline.example",
					Phone:          "604-555-0111",
					TaxNumber:      "BN-4102",
					BillingLine1:   "88 Water Street",
					BillingLine2:   "Vancouver BC",
					BillingCountry: "CA",
					IsActive:       true,
				},
				{
					Row:            4,
					DisplayName:    "Northwind Retail",
					CompanyName:    "Northwind Retail",
					Email:          "ap@northwind.example",
					Phone:          "902-555-0112",
					TaxNumber:      "BN-4103",
					BillingLine1:   "4 Market Square",
					BillingLine2:   "Halifax NS",
					BillingCountry: "CA",
					IsActive:       true,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := fixture(t, tt.file)

			got, err := ParseCustomers(file)
			if err != nil {
				t.Fatalf("ParseCustomers: %v", err)
			}
			if got.Role != ContactRoleCustomer {
				t.Fatalf("role = %q, want %q", got.Role, ContactRoleCustomer)
			}
			if got.Format != ContactFormatQuickBooksList {
				t.Fatalf("format = %q, want %q", got.Format, ContactFormatQuickBooksList)
			}
			if !reflect.DeepEqual(got.Rows, tt.want) {
				t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, tt.want)
			}
		})
	}
}

func TestParseVendorsOracleFixtures(t *testing.T) {
	tests := []struct {
		name string
		file string
		want []ContactRow
	}{
		{
			name: "opening-balance",
			file: "opening-balance/vendors.csv",
			want: []ContactRow{
				{
					Row:          2,
					DisplayName:  "Prairie Paper Supply",
					CompanyName:  "Prairie Paper Supply",
					Phone:        "403-555-0101",
					BillingLine1: "Prairie Paper Supply",
					BillingLine2: "220 Industrial Avenue, Calgary AB T2E 2P2",
					IsActive:     true,
				},
				{
					Row:          3,
					DisplayName:  "Atlas Equipment Rental",
					CompanyName:  "Atlas Equipment Rental",
					Phone:        "204-555-0199",
					BillingLine1: "Atlas Equipment Rental",
					BillingLine2: "75 King Edward Street, Winnipeg MB R3B 0N2",
					IsActive:     true,
				},
			},
		},
		{
			name: "full-history-reconstruction",
			file: "full-history-reconstruction/vendors.csv",
			want: []ContactRow{
				{
					Row:          2,
					DisplayName:  "Summit Paper Co.",
					CompanyName:  "Summit Paper Co.",
					Phone:        "403-555-0120",
					BillingLine1: "Summit Paper Co.",
					BillingLine2: "220 Industrial Avenue, Calgary AB T2E 2P2",
					IsActive:     true,
				},
				{
					Row:          3,
					DisplayName:  "Copperline Fabrication",
					CompanyName:  "Copperline Fabrication",
					Phone:        "204-555-0121",
					BillingLine1: "Copperline Fabrication",
					BillingLine2: "75 King Edward Street, Winnipeg MB R3B 0N2",
					IsActive:     true,
				},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			file := fixture(t, tt.file)

			got, err := ParseVendors(file)
			if err != nil {
				t.Fatalf("ParseVendors: %v", err)
			}
			if got.Role != ContactRoleVendor {
				t.Fatalf("role = %q, want %q", got.Role, ContactRoleVendor)
			}
			if got.Format != ContactFormatQuickBooksList {
				t.Fatalf("format = %q, want %q", got.Format, ContactFormatQuickBooksList)
			}
			if !reflect.DeepEqual(got.Rows, tt.want) {
				t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, tt.want)
			}
		})
	}
}

func TestParseContactsTemplate(t *testing.T) {
	input := "display_name,company_name,first_name,last_name,email,phone,tax_number," +
		"billing_line1,billing_line2,billing_city,billing_region,billing_postal_code,billing_country," +
		"shipping_line1,shipping_line2,shipping_city,shipping_region,shipping_postal_code,shipping_country," +
		"notes,is_active\n" +
		`"Acme Construction Ltd.",Acme Construction Ltd.,Jane,Doe,jane@example.com,555-0100,TAX-1,` +
		`123 Main St,Suite 4,Toronto,ON,M5V 0J3,CA,9 Dock Rd,Unit B,Vancouver,BC,V6B 1A1,CA,Net 30,false` + "\n"

	got, err := ParseContacts(strings.NewReader(input), ContactRoleCustomer)
	if err != nil {
		t.Fatalf("ParseContacts: %v", err)
	}
	if got.Format != ContactFormatTemplate {
		t.Fatalf("format = %q, want %q", got.Format, ContactFormatTemplate)
	}
	if got.Role != ContactRoleCustomer {
		t.Fatalf("role = %q, want %q", got.Role, ContactRoleCustomer)
	}

	want := []ContactRow{{
		Row:                2,
		DisplayName:        "Acme Construction Ltd.",
		CompanyName:        "Acme Construction Ltd.",
		FirstName:          "Jane",
		LastName:           "Doe",
		Email:              "jane@example.com",
		Phone:              "555-0100",
		TaxNumber:          "TAX-1",
		BillingLine1:       "123 Main St",
		BillingLine2:       "Suite 4",
		BillingCity:        "Toronto",
		BillingRegion:      "ON",
		BillingPostalCode:  "M5V 0J3",
		BillingCountry:     "CA",
		ShippingLine1:      "9 Dock Rd",
		ShippingLine2:      "Unit B",
		ShippingCity:       "Vancouver",
		ShippingRegion:     "BC",
		ShippingPostalCode: "V6B 1A1",
		ShippingCountry:    "CA",
		Notes:              "Net 30",
		// The template's extra is_active column is ignored; template rows are
		// always active.
		IsActive: true,
	}}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseContactsQuickBooksPreamblePaddingAndFallbacks(t *testing.T) {
	input := "Customer List\n" +
		",Active Status,Customer,Company,First Name,Last Name,Main Phone,Alt. Phone,Main Email," +
		"Tax Country,Business Number,Invoice to 1,Invoice to 2,Invoice to 3,Invoice to 4,Invoice to 5," +
		"Ship to 1,Ship to 2\n" +
		",Active,Acme Ltd.,Acme Ltd.,,,,555-0199,a@example.com,United States,TAX-9," +
		"1 Main St,Suite 2,Springfield IL,USA,,2 Dock Rd,Unit B\n" +
		",Inactive,Old Co.,Old Co.,,,,,,,,,,,,,,\n"

	got, err := ParseContacts(strings.NewReader(input), ContactRoleCustomer)
	if err != nil {
		t.Fatalf("ParseContacts: %v", err)
	}
	if got.Format != ContactFormatQuickBooksList {
		t.Fatalf("format = %q, want %q", got.Format, ContactFormatQuickBooksList)
	}

	want := []ContactRow{
		{
			Row:            2,
			DisplayName:    "Acme Ltd.",
			CompanyName:    "Acme Ltd.",
			Email:          "a@example.com",
			Phone:          "555-0199", // falls back to Alt. Phone
			TaxNumber:      "TAX-9",
			BillingLine1:   "1 Main St",
			BillingLine2:   "Suite 2, Springfield IL, USA",
			BillingCountry: "US",
			ShippingLine1:  "2 Dock Rd",
			ShippingLine2:  "Unit B",
			IsActive:       true,
		},
		{
			Row:         3,
			DisplayName: "Old Co.",
			CompanyName: "Old Co.",
			IsActive:    false,
		},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseContactsWindows1252AndBOM(t *testing.T) {
	// 0xE9 is é in Windows-1252, which is not valid UTF-8 on its own.
	input := "\uFEFFdisplay_name,company_name,email,phone,billing_line1,billing_country\n" +
		"Caf\xe9 Bakery,Caf\xe9 Bakery,cafe@example.com,555-0100,1 Rue Principale,CA\n"

	got, err := ParseCustomers(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseCustomers: %v", err)
	}
	if len(got.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(got.Rows))
	}

	row := got.Rows[0]
	if row.DisplayName != "Café Bakery" || row.CompanyName != "Café Bakery" {
		t.Fatalf("row = %#v", row)
	}
	if row.Email != "cafe@example.com" || row.Phone != "555-0100" ||
		row.BillingLine1 != "1 Rue Principale" || row.BillingCountry != "CA" {
		t.Fatalf("row = %#v", row)
	}
}

func TestParseContactsSkipsBlankAndNamelessRows(t *testing.T) {
	input := "display_name,company_name\n" +
		"First Co.,First Co.\n" +
		"\n" +
		"Second Co.,Second Co.\n" +
		",,,\n" +
		"Third Co.,Third Co.\n"

	got, err := ParseCustomers(strings.NewReader(input))
	if err != nil {
		t.Fatalf("ParseCustomers: %v", err)
	}

	want := []ContactRow{
		{Row: 2, DisplayName: "First Co.", CompanyName: "First Co.", IsActive: true},
		{Row: 3, DisplayName: "Second Co.", CompanyName: "Second Co.", IsActive: true},
		{Row: 4, DisplayName: "Third Co.", CompanyName: "Third Co.", IsActive: true},
	}
	if !reflect.DeepEqual(got.Rows, want) {
		t.Fatalf("rows\n got: %#v\nwant: %#v", got.Rows, want)
	}
}

func TestParseContactsNoHeader(t *testing.T) {
	for name, input := range map[string]string{
		"unrelated columns": "foo,bar\n1,2\n",
		"empty":             "",
		"preamble only":     "Customer List\n\n,,,\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := ParseCustomers(strings.NewReader(input))
			if !errors.Is(err, ErrNoContactHeader) {
				t.Fatalf("err = %v, want ErrNoContactHeader", err)
			}
		})
	}
}

func TestParseContactsNilReader(t *testing.T) {
	if _, err := ParseCustomers(nil); err == nil {
		t.Fatal("ParseCustomers(nil) error = nil, want error")
	}
	if _, err := ParseVendors(nil); err == nil {
		t.Fatal("ParseVendors(nil) error = nil, want error")
	}
	if _, err := ParseContacts(nil, ContactRoleCustomer); err == nil {
		t.Fatal("ParseContacts(nil) error = nil, want error")
	}
}

func TestQuickBooksCountry(t *testing.T) {
	tests := map[string]string{
		"":                         "",
		"Canada":                   "CA",
		" CAN ":                    "CA",
		"can":                      "CA",
		"United States":            "US",
		"united states of america": "US",
		"USA":                      "US",
		"us":                       "US",
		"gb":                       "GB",
		"C":                        "C",
		"ß":                        "ß",
		"United Kingdom":           "",
		"Mexico":                   "",
	}

	for value, want := range tests {
		if got := quickBooksCountry(value); got != want {
			t.Errorf("quickBooksCountry(%q) = %q, want %q", value, got, want)
		}
	}
}
