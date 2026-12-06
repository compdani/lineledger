package exports

type openingCSV struct {
	required []string
	optional []string
	examples [][]string
}

var openingCSVs = map[string]openingCSV{
	"trial_balance": {[]string{"account_code"}, []string{"debit", "credit"}, [][]string{
		{"1000", "12500.00", ""}, {"1100", "4200.00", ""}, {"1300", "1800.00", ""}, {"2000", "", "2350.00"}, {"3900", "", "16150.00"},
	}},
	"customer_balances": {[]string{"customer_display_name", "balance"}, []string{"document_no"}, [][]string{
		{"Acme Landscaping", "1250.00", "INV 27/10020"}, {"Beeline Couriers", "-75.00", "CM-2027-004"},
	}},
	"vendor_balances": {[]string{"vendor_display_name", "balance"}, []string{"document_no"}, [][]string{
		{"Office Supply Co.", "425.00", "BILL-88213"}, {"Fraser Fuel", "-30.00", "VC-2027-009"},
	}},
	"outstanding_cheques": {[]string{"bank_account_code", "cheque_no", "cheque_date", "payee_name", "amount", "memo"}, nil, [][]string{
		{"1000", "4021", "2026-05-14", "Acme Roofing", "200.00", "Outstanding at conversion"},
	}},
	"deposits_in_transit": {[]string{"bank_account_code", "deposit_date", "description", "amount", "memo"}, nil, [][]string{
		{"1000", "2026-06-29", "June 29 daily takings", "50.00", "In transit at conversion"},
	}},
}

func OpeningBalanceRequiredHeaders(step string) []string {
	return openingCSVs[step].required
}

func OpeningBalanceTemplate(step string) (Template, bool) {
	filename := "opening-balances-" + step + "-template.csv"
	if shape, ok := openingCSVs[step]; ok {
		headers := append(append([]string{}, shape.required...), shape.optional...)
		return Template{Filename: filename, ContentType: "text/csv; charset=UTF-8", Body: csvBytes(headers, shape.examples)}, true
	}
	switch step {
	case "inventory":
		template, ok := MigrationTemplate("inventory_opening_balance")
		template.Filename = filename
		return template, ok
	case "fixed_assets":
		template, ok := MigrationTemplate(step)
		template.Filename = filename
		return template, ok
	default:
		return Template{}, false
	}
}
