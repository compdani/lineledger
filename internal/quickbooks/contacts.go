package quickbooks

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// ContactRole selects which side of the customers/vendors import a file feeds.
type ContactRole string

const (
	// ContactRoleCustomer marks the row as a customer contact.
	ContactRoleCustomer ContactRole = "customer"

	// ContactRoleVendor marks the row as a vendor contact.
	ContactRoleVendor ContactRole = "vendor"
)

// ContactRow is one normalized contact row. Empty strings mean the source cell
// was absent or blank, matching the nullable fields in AbstractContactImporter.
//
// Row is the 1-based import row used in diagnostics. Like the Laravel
// importer, data rows start at 2 even when the header follows a report
// preamble; skipped (nameless) rows are not counted.
type ContactRow struct {
	Row int `json:"row"`

	DisplayName string `json:"display_name"`
	CompanyName string `json:"company_name,omitempty"`
	FirstName   string `json:"first_name,omitempty"`
	LastName    string `json:"last_name,omitempty"`
	Email       string `json:"email,omitempty"`
	Phone       string `json:"phone,omitempty"`
	TaxNumber   string `json:"tax_number,omitempty"`

	BillingLine1      string `json:"billing_line1"`
	BillingLine2      string `json:"billing_line2"`
	BillingCity       string `json:"billing_city"`
	BillingRegion     string `json:"billing_region"`
	BillingPostalCode string `json:"billing_postal_code"`
	BillingCountry    string `json:"billing_country"`

	ShippingLine1      string `json:"shipping_line1"`
	ShippingLine2      string `json:"shipping_line2"`
	ShippingCity       string `json:"shipping_city"`
	ShippingRegion     string `json:"shipping_region"`
	ShippingPostalCode string `json:"shipping_postal_code"`
	ShippingCountry    string `json:"shipping_country"`

	Notes    string `json:"notes,omitempty"`
	IsActive bool   `json:"is_active"`
}

// ContactFormat identifies which of the two accepted contact CSV layouts was
// read.
type ContactFormat string

const (
	// ContactFormatTemplate is LineLedger's own contact template:
	// display_name, company_name, ..., notes.
	ContactFormatTemplate ContactFormat = "template"

	// ContactFormatQuickBooksList is a native QuickBooks Desktop
	// "Customer List" or "Vendor List" export.
	ContactFormatQuickBooksList ContactFormat = "quickbooks_list"
)

// ContactsFile is the parse result for one customer or vendor CSV.
type ContactsFile struct {
	Role   ContactRole   `json:"role"`
	Format ContactFormat `json:"format"`
	Rows   []ContactRow  `json:"rows"`
}

// ErrNoContactHeader is returned when no supported header row can be found,
// including for an empty input. The text matches
// AbstractContactImporter::normalizedRows so callers can show the same
// instruction as the Laravel importer. It is treated as a row 0 error.
var ErrNoContactHeader = errors.New(`Could not find a header row. Use the template columns (display_name, …) or a QuickBooks "Customer List" / "Vendor List" export (with a Customer or Vendor column).`)

// ParseCustomers reads a customer CSV: the native template or a QuickBooks
// "Customer List" export.
func ParseCustomers(r io.Reader) (ContactsFile, error) {
	return ParseContacts(r, ContactRoleCustomer)
}

// ParseVendors reads a vendor CSV: the native template or a QuickBooks
// "Vendor List" export.
func ParseVendors(r io.Reader) (ContactsFile, error) {
	return ParseContacts(r, ContactRoleVendor)
}

// ParseContacts reads either a LineLedger contact template or a native
// QuickBooks Desktop Customer/Vendor List CSV. It is pure: it performs no
// tenant lookups and no writes.
//
// Preamble rows before the header, BOMs, Windows-1252 bytes, padding columns,
// blank rows and variable field counts are tolerated. The native template
// header wins when a row happens to contain both accepted header sets.
//
// Rows with a blank display name (QuickBooks report totals and spacing rows)
// are skipped. A native template row is always active; a QuickBooks row is
// active unless Active Status says "inactive". Address city, region and postal
// code are left empty because QuickBooks exports them inside the free-form
// address lines, which are collapsed into BillingLine2/ShippingLine2 exactly
// as AbstractContactImporter::qbAddressLines does.
func ParseContacts(r io.Reader, role ContactRole) (ContactsFile, error) {
	if r == nil {
		return ContactsFile{}, errors.New("quickbooks: parse contacts: nil reader")
	}

	reader := csv.NewReader(r)
	reader.FieldsPerRecord = -1
	reader.LazyQuotes = true

	columns, format, err := readContactHeader(reader)
	if err != nil {
		return ContactsFile{}, err
	}

	contacts := ContactsFile{
		Role:   role,
		Format: format,
		Rows:   make([]ContactRow, 0),
	}

	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ContactsFile{}, fmt.Errorf("quickbooks: read contacts CSV: %w", err)
		}

		row, keep := parseContactRow(record, columns, format)
		if !keep {
			continue
		}

		row.Row = len(contacts.Rows) + 2
		contacts.Rows = append(contacts.Rows, row)
	}

	return contacts, nil
}

func readContactHeader(reader *csv.Reader) (map[string]int, ContactFormat, error) {
	for {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return nil, "", ErrNoContactHeader
		}
		if err != nil {
			return nil, "", fmt.Errorf("quickbooks: read contacts CSV: %w", err)
		}

		columns := headerMap(record)

		_, native := columns["display_name"]
		_, customer := columns["customer"]
		_, vendor := columns["vendor"]

		if native {
			return columns, ContactFormatTemplate, nil
		}
		if customer || vendor {
			return columns, ContactFormatQuickBooksList, nil
		}
	}
}

func parseContactRow(record []string, columns map[string]int, format ContactFormat) (ContactRow, bool) {
	if format == ContactFormatTemplate {
		return parseTemplateContact(record, columns)
	}
	return parseQuickBooksContact(record, columns)
}

func parseTemplateContact(record []string, columns map[string]int) (ContactRow, bool) {
	row := ContactRow{
		DisplayName:        cell(record, columns, "display_name"),
		CompanyName:        cell(record, columns, "company_name"),
		FirstName:          cell(record, columns, "first_name"),
		LastName:           cell(record, columns, "last_name"),
		Email:              cell(record, columns, "email"),
		Phone:              cell(record, columns, "phone"),
		TaxNumber:          cell(record, columns, "tax_number"),
		BillingLine1:       cell(record, columns, "billing_line1"),
		BillingLine2:       cell(record, columns, "billing_line2"),
		BillingCity:        cell(record, columns, "billing_city"),
		BillingRegion:      cell(record, columns, "billing_region"),
		BillingPostalCode:  cell(record, columns, "billing_postal_code"),
		BillingCountry:     cell(record, columns, "billing_country"),
		ShippingLine1:      cell(record, columns, "shipping_line1"),
		ShippingLine2:      cell(record, columns, "shipping_line2"),
		ShippingCity:       cell(record, columns, "shipping_city"),
		ShippingRegion:     cell(record, columns, "shipping_region"),
		ShippingPostalCode: cell(record, columns, "shipping_postal_code"),
		ShippingCountry:    cell(record, columns, "shipping_country"),
		Notes:              cell(record, columns, "notes"),
		// The template has no Active Status column; template rows are active.
		IsActive: true,
	}

	if row.DisplayName == "" {
		return ContactRow{}, false
	}
	return row, true
}

func parseQuickBooksContact(record []string, columns map[string]int) (ContactRow, bool) {
	// Customers use "Invoice to"/"Ship to"; vendors use "Bill from"/"Ship
	// from". The presence of the first line selects the prefix, as in
	// AbstractContactImporter::mapQuickBooksRow.
	billPrefix := "invoice to "
	if _, ok := columns["bill from 1"]; ok {
		billPrefix = "bill from "
	}
	shipPrefix := "ship to "
	if _, ok := columns["ship from 1"]; ok {
		shipPrefix = "ship from "
	}

	billingLine1, billingLine2 := quickBooksAddressLines(record, columns, billPrefix)
	shippingLine1, shippingLine2 := quickBooksAddressLines(record, columns, shipPrefix)

	row := ContactRow{
		DisplayName:    firstNonEmpty(cell(record, columns, "customer"), cell(record, columns, "vendor")),
		CompanyName:    cell(record, columns, "company"),
		FirstName:      cell(record, columns, "first name"),
		LastName:       cell(record, columns, "last name"),
		Email:          cell(record, columns, "main email"),
		Phone:          firstNonEmpty(cell(record, columns, "main phone"), cell(record, columns, "alt. phone")),
		TaxNumber:      cell(record, columns, "business number"),
		BillingLine1:   billingLine1,
		BillingLine2:   billingLine2,
		BillingCountry: quickBooksCountry(cell(record, columns, "tax country")),
		ShippingLine1:  shippingLine1,
		ShippingLine2:  shippingLine2,
		// Only an explicit Active Status of "inactive" deactivates a row.
		IsActive: strings.ToLower(cell(record, columns, "active status")) != "inactive",
	}

	if row.DisplayName == "" {
		return ContactRow{}, false
	}
	return row, true
}

// quickBooksAddressLines collapses the 5-line free-form block into line1 plus
// the non-empty remaining lines joined with ", ". PHP's array_filter also drops
// a literal "0", so it is skipped here too.
func quickBooksAddressLines(record []string, columns map[string]int, prefix string) (string, string) {
	line1 := cell(record, columns, prefix+"1")

	rest := make([]string, 0, 4)
	for _, suffix := range []string{"2", "3", "4", "5"} {
		value := cell(record, columns, prefix+suffix)
		if value == "" || value == "0" {
			continue
		}
		rest = append(rest, value)
	}

	return line1, strings.Join(rest, ", ")
}

// quickBooksCountry maps a QuickBooks country name to the 2-letter code the
// contacts table stores. Unknown longer values are dropped rather than
// overflowing the column, matching AbstractContactImporter::qbCountry.
func quickBooksCountry(value string) string {
	if value == "" {
		return ""
	}

	switch strings.ToLower(trimCell(value)) {
	case "canada", "ca", "can":
		return "CA"
	case "united states", "united states of america", "usa", "us":
		return "US"
	}

	if utf8.RuneCountInString(value) <= 2 {
		return asciiUpper(value)
	}
	return ""
}

// asciiUpper mirrors PHP's strtoupper, which only folds ASCII letters. That
// matters for the 2-character fallback above, where mb_strlen counts
// characters but strtoupper works on bytes.
func asciiUpper(value string) string {
	upper := []byte(value)
	for i, c := range upper {
		if c >= 'a' && c <= 'z' {
			upper[i] = c - ('a' - 'A')
		}
	}
	return string(upper)
}
