package reporting

import (
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
)

type DocumentSpec struct {
	Path, title, collection, number, date, lines, parent string
	Section                                              auth.Section
}

var DocumentSpecs = []DocumentSpec{
	{"invoices", "Invoice", ledger.CollectionInvoices, "invoice_no", "invoice_date", ledger.CollectionInvoiceLines, "invoice", auth.SectionCustomers},
	{"credit-memos", "Credit Memo", ledger.CollectionCreditMemos, "credit_memo_no", "credit_memo_date", ledger.CollectionCreditMemoLines, "credit_memo", auth.SectionCustomers},
	{"estimates", "Estimate", ledger.CollectionEstimates, "estimate_no", "estimate_date", ledger.CollectionEstimateLines, "estimate", auth.SectionCustomers},
	{"sales-orders", "Sales Order", ledger.CollectionSalesOrders, "order_no", "order_date", ledger.CollectionSalesOrderLines, "sales_order", auth.SectionCustomers},
	{"sales-receipts", "Sales Receipt", ledger.CollectionSalesReceipts, "sales_receipt_no", "receipt_date", ledger.CollectionSalesReceiptLines, "sales_receipt", auth.SectionCustomers},
	{"receipts", "Customer Receipt", ledger.CollectionCustomerReceipts, "receipt_no", "receipt_date", ledger.CollectionReceiptApplications, "customer_receipt", auth.SectionCustomers},
	{"bills", "Bill", ledger.CollectionBills, "bill_no", "bill_date", ledger.CollectionBillLines, "bill", auth.SectionVendors},
	{"reimbursements", "Reimbursement", ledger.CollectionBills, "bill_no", "bill_date", ledger.CollectionBillLines, "bill", auth.SectionEmployees},
	{"bill-payments", "Bill Payment", ledger.CollectionBillPayments, "payment_no", "payment_date", ledger.CollectionBillPaymentApplications, "bill_payment", auth.SectionVendors},
	{"purchase-orders", "Purchase Order", ledger.CollectionPurchaseOrders, "po_no", "po_date", ledger.CollectionPurchaseOrderLines, "purchase_order", auth.SectionVendors},
	{"vendor-credits", "Vendor Credit", ledger.CollectionVendorCredits, "vendor_credit_no", "vendor_credit_date", ledger.CollectionVendorCreditLines, "vendor_credit", auth.SectionVendors},
	{"cheques", "Cheque", ledger.CollectionCheques, "cheque_no", "cheque_date", ledger.CollectionChequeLines, "cheque", auth.SectionBanking},
}

// DocumentFilenameCharacters matches characters removed from PDF file names.
var DocumentFilenameCharacters = regexp.MustCompile(`[^A-Za-z0-9_-]+`)

// LoadDocument builds the one PDF of a business document. Printing, the portal
// and every email use it.
func LoadDocument(app core.App, company *core.Record, spec DocumentSpec, id int64, paymentCheque bool) (DocumentPDF, string, error) {
	var doc DocumentPDF
	record, err := app.FindFirstRecordByFilter(spec.collection, "company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return doc, "", ledger.ErrDocumentNotFound
	}
	if err != nil {
		return doc, "", err
	}
	switch {
	case spec.Path == "bills" && record.GetString("bill_type") != "vendor",
		spec.Path == "reimbursements" && record.GetString("bill_type") != "employee_reimbursement":
		return doc, "", ledger.ErrDocumentNotFound
	}
	doc = NewDocumentPDF(company, spec.title, record.GetString(spec.number))
	doc.splitHeader = true
	if spec.Path == "receipts" {
		doc.printHeading, doc.numberLabel = "RECEIPT", "Receipt #"
	}
	if spec.Path == "bill-payments" {
		doc.printHeading, doc.numberLabel = "PAYMENT", "Payment #"
	}
	if spec.Path == "invoices" {
		ApplyInvoiceFormStyle(app, company, record, &doc)
	}
	doc.LoadLogo(app, company)
	if doc.Number == "" {
		return doc, "", ledger.ErrDocumentNotFound
	}
	if currency := record.GetString("currency_code"); currency != "" {
		doc.Currency = currency
	}
	doc.Date = DocumentDate(record.GetString(spec.date))
	doc.ChequeDate = record.GetString(spec.date)
	doc.Cheque = spec.Path == "cheques" || paymentCheque

	lookup := func(collection, id string) (*core.Record, error) {
		return printRelatedRecord(app, company.Id, collection, id)
	}
	contactField := "contact"
	if spec.Path == "cheques" {
		contactField = "payee_contact"
	}
	contact, err := lookup(ledger.CollectionContacts, record.GetString(contactField))
	if err != nil {
		return doc, "", err
	}
	billPDF := spec.Path == "bills" || spec.Path == "reimbursements"
	purchaseOrderPDF := spec.Path == "purchase-orders"
	doc.Recipient, doc.Address = DocumentContact(contact, "billing")
	switch spec.Section {
	case auth.SectionCustomers:
		doc.RecipientLabel = "Bill To"
	case auth.SectionVendors:
		doc.RecipientLabel = "Vendor"
	case auth.SectionEmployees:
		doc.RecipientLabel = "Employee"
	}
	reimbursement := spec.Path == "reimbursements"
	switch spec.Path {
	case "receipts":
		doc.RecipientLabel = "Received From"
	case "bill-payments":
		doc.RecipientLabel = "Paid To"
		if record.GetString("payment_type") == "employee_reimbursement" {
			doc.Title = "Reimbursement Payment"
		}
	}
	if reimbursement {
		// Laravel's bill Blade uses "Pay To" for a reimbursement instead of
		// the vendor label.
		doc.RecipientLabel = "Pay To"
	}
	if doc.Cheque {
		doc.RecipientLabel = "Pay to the order of"
		if value := record.GetString("payee_name"); value != "" {
			doc.Recipient = value
		}
		if address := DocumentAddress(record, "payee"); len(address) > 0 {
			doc.Address = address
		}
		if paymentCheque {
			// Laravel's bill-payment cheque prints no address; only the direct
			// cheque path carries the payee snapshot.
			doc.Address = nil
		}
	}
	method, err := lookup("payment_methods", record.GetString("payment_method"))
	if err != nil {
		return doc, "", err
	}
	prefix := strings.ReplaceAll(strings.ToLower(doc.Title), " ", "-")
	switch spec.Path {
	case "receipts":
		prefix = "receipt"
	case "bill-payments":
		prefix = "payment"
	}
	filename := prefix + "-" + doc.Number
	if paymentCheque {
		if method == nil || !method.GetBool("is_cheque") || record.GetString("reference") == "" {
			return doc, "", ledger.ErrDocumentNotFound
		}
		doc.Title, doc.Number = "Cheque", record.GetString("reference")
		filename = "cheque-" + doc.Number
	}
	if method != nil && !billPDF && !purchaseOrderPDF {
		doc.AddDetail("Payment Method", method.GetString("name"))
	}
	expectedLabel := "Expected Date"
	if purchaseOrderPDF || spec.Path == "sales-orders" {
		// Laravel's PO/SO Blade calls this column "Expected".
		expectedLabel = "Expected"
	}
	for _, field := range []struct{ field, label string }{
		{"due_date", "Due Date"}, {"expires_on", "Valid Until"}, {"expected_date", expectedLabel}, {"ship_date", "Ship Date"},
	} {
		if billPDF && field.field != "due_date" {
			continue
		}
		if purchaseOrderPDF && field.field != "expected_date" {
			continue
		}
		if reimbursement && field.field == "due_date" {
			// Laravel's bill Blade hides the Terms/Due Date block on a
			// reimbursement.
			continue
		}
		doc.AddDetail(field.label, DocumentDate(record.GetString(field.field)))
	}
	for _, field := range []struct{ field, label string }{
		{"customer_po", "Customer PO"}, {"vendor_reference", "Reference"}, {"reference", "Reference"},
		{"ship_via", "Ship Via"}, {"fob", "FOB"}, {"tracking_no", "Tracking #"},
	} {
		if billPDF && field.field != "vendor_reference" {
			continue
		}
		if purchaseOrderPDF {
			continue
		}
		if reimbursement && field.field == "vendor_reference" {
			// The same Blade hides the Reference box for reimbursements.
			continue
		}
		doc.AddDetail(field.label, record.GetString(field.field))
	}
	for _, rel := range []struct{ field, collection, value, label string }{
		{"terms", "payment_terms", "name", "Terms"}, {"sales_rep", ledger.CollectionContacts, "display_name", "Sales Rep"},
		{"deposit_to_account", ledger.CollectionAccounts, "name", "Deposit To"}, {"paid_from_account", ledger.CollectionAccounts, "name", "Paid From"},
		{"bank_account", ledger.CollectionAccounts, "name", "Bank Account"},
	} {
		if billPDF && rel.field != "terms" {
			continue
		}
		if purchaseOrderPDF && rel.field != "terms" {
			continue
		}
		if reimbursement && rel.field == "terms" {
			continue
		}
		ref, err := lookup(rel.collection, record.GetString(rel.field))
		if err != nil {
			return doc, "", err
		}
		if ref != nil {
			doc.AddDetail(rel.label, ref.GetString(rel.value))
			if rel.label == "Bank Account" || rel.label == "Paid From" {
				doc.ChequeBankName = ref.GetString(rel.value)
			}
		}
	}
	switch spec.Path {
	case "invoices", "sales-orders", "credit-memos":
		doc.ShipTo = DocumentAddress(contact, "shipping")
	case "purchase-orders":
		// Laravel's PO Blade always builds the Ship To block from ship_to
		// plus the company's address line 1 and locality line — not a
		// fallback that drops the company address when ship_to is set.
		settings := loadDocumentPDFSettings(company)
		shipTo := strings.FieldsFunc(record.GetString("ship_to"), func(r rune) bool { return r == '\n' })
		companyLines := documentAddressLines(settings.AddressLine1, "", settings.AddressCity,
			company.GetString("address_region"), settings.AddressPostalCode, "")
		doc.ShipTo = append(shipTo, companyLines...)
	}
	// The memo is an internal note. Laravel prints only the customer or vendor
	// message, except on a sales receipt and on the cheque itself.
	var printed []string
	switch {
	case doc.Cheque || paymentCheque || spec.Path == "sales-receipts":
		printed = []string{"memo"}
	case spec.Path != "bills" && !reimbursement:
		printed = []string{"customer_message", "vendor_message"}
	}
	for _, field := range printed {
		if value := strings.TrimSpace(record.GetString(field)); value != "" {
			doc.Notes = append(doc.Notes, value)
		}
	}

	switch spec.Path {
	case "receipts":
		err = printApplications(app, company.Id, spec, record, &doc, "invoice", ledger.CollectionInvoices, "invoice_no", "invoice_date")
	case "bill-payments":
		err = printApplications(app, company.Id, spec, record, &doc, "bill", ledger.CollectionBills, "bill_no", "bill_date")
	default:
		err = printDocumentLines(app, company.Id, spec, record, &doc)
	}
	if err != nil {
		return doc, "", err
	}
	if spec.Path == "receipts" || spec.Path == "bill-payments" || spec.Path == "cheques" {
		doc.AddTotal("Total", record.GetInt64("amount_cents"))
		return doc, filename, nil
	}
	if spec.Path == "invoices" {
		if schedule, err := ledger.InvoicePaymentScheduleFor(app, record); err == nil {
			for _, row := range schedule.Requests {
				status := "Requested"
				switch row.Status {
				case "paid":
					status = "Paid"
				case "cancelled":
					status = "Cancelled"
				}
				doc.paymentSchedule = append(doc.paymentSchedule, documentScheduleRow{
					Label: row.Label, Due: DocumentDate(row.DueDate), Amount: DocumentMoney(int64(row.AmountCents)), Status: status,
				})
			}
		}
	}
	doc.AddTotal("Total", record.GetInt64("total_cents"))
	switch {
	case spec.Path == "bills" || reimbursement:
		// Laravel's bill Blade shows Paid and Balance Due only once a payment
		// exists, and folds reconciled amounts into the balance without a
		// separate Reconciled line.
		paid, reconciled := record.GetInt64("amount_paid_cents"), record.GetInt64("reconciled_cents")
		if paid > 0 {
			doc.AddTotal("Paid", paid)
			doc.AddTotal("Balance Due", record.GetInt64("total_cents")-paid-reconciled)
		}
	case spec.collection == ledger.CollectionInvoices:
		paid, reconciled := record.GetInt64("amount_paid_cents"), record.GetInt64("reconciled_cents")
		if paid != 0 {
			doc.AddTotal("Amount Paid", paid)
		}
		if reconciled != 0 {
			doc.AddTotal("Reconciled", reconciled)
		}
		doc.AddTotal("Balance Due", record.GetInt64("total_cents")-paid-reconciled)
	}
	return doc, filename, nil
}

func printRelatedRecord(app core.App, company, collection, id string) (*core.Record, error) {
	if id == "" {
		return nil, nil
	}
	record, err := app.FindRecordById(collection, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if record.GetString("company") != company {
		return nil, nil
	}
	return record, nil
}

func printApplications(app core.App, company string, spec DocumentSpec, record *core.Record, doc *DocumentPDF, targetField, targetTable, number, date string) error {
	applications, err := app.FindRecordsByFilter(spec.lines, "company = {:company} && "+spec.parent+" = {:doc}", "public_id",
		0, 0, dbx.Params{"company": company, "doc": record.Id})
	if err != nil {
		return err
	}
	// Only the cheque's stub describes each document, with its memo.
	doc.Columns = []DocumentColumn{{Label: "Document", Weight: 2}, {Label: "Date", Weight: 2}}
	if doc.Cheque {
		doc.Columns = append(doc.Columns, DocumentColumn{Label: "Description", Weight: 4})
	}
	doc.Columns = append(doc.Columns, DocumentColumn{Label: "Amount Applied", Weight: 2, Numeric: true})
	var applied int64
	for _, application := range applications {
		target, err := printRelatedRecord(app, company, targetTable, application.GetString(targetField))
		if err != nil {
			return err
		}
		amount := application.GetInt64("amount_cents")
		applied += amount
		row := []string{"", ""}
		var memo string
		if target != nil {
			row[0], row[1], memo = target.GetString(number), DocumentDate(target.GetString(date)), target.GetString("memo")
		}
		if doc.Cheque {
			row = append(row, memo)
		}
		row = append(row, DocumentMoney(amount))
		doc.Rows = append(doc.Rows, row)
	}
	if open := record.GetInt64("amount_cents") - applied; open != 0 && !doc.Cheque {
		doc.AddTotal("Unapplied Amount", open)
	}
	return nil
}

func printDocumentLines(app core.App, company string, spec DocumentSpec, record *core.Record, doc *DocumentPDF) error {
	lines, err := app.FindRecordsByFilter(spec.lines, "company = {:company} && "+spec.parent+" = {:doc}", "line_order,public_id",
		0, 0, dbx.Params{"company": company, "doc": record.Id})
	if err != nil {
		return err
	}
	if doc.Cheque {
		doc.Columns = []DocumentColumn{{Label: "Account", Weight: 3}, {Label: "Description", Weight: 5}, {Label: "Amount", Weight: 2, Numeric: true}}
		for _, line := range lines {
			account, err := printRelatedRecord(app, company, ledger.CollectionAccounts, line.GetString("account"))
			if err != nil {
				return err
			}
			var name string
			if account != nil {
				code := strings.TrimSpace(account.GetString("code"))
				title := strings.TrimSpace(account.GetString("name"))
				switch {
				case code == "":
					name = title
				case title == "":
					name = code
				default:
					name = code + " · " + title
				}
			}
			doc.Rows = append(doc.Rows, []string{name, line.GetString("description"), DocumentMoney(line.GetInt64("amount_cents") + line.GetInt64("tax_cents"))})
		}
		return nil
	}

	type taxTotal struct {
		label string
		cents int64
	}
	taxTotals := map[string]*taxTotal{}
	var taxOrder []string
	var taxSum int64
	doc.ConfigureLineColumns()
	for _, line := range lines {
		if doc.HideZeroQuantity && strings.Trim(line.GetString("quantity"), "-0.") == "" {
			continue
		}
		item, err := printRelatedRecord(app, company, ledger.CollectionItems, line.GetString("item"))
		if err != nil {
			return err
		}
		values := map[string]string{
			"description": line.GetString("description"), "quantity": DocumentQuantity(line.GetString("quantity")),
			"unit": DocumentMoney(line.GetInt64("unit_price_cents")), "date": DocumentDate(line.GetString("service_date")),
			"amount": DocumentMoney(line.GetInt64("line_subtotal_cents")),
		}
		if spec.Path == "sales-receipts" {
			values["amount"] = DocumentMoney(line.GetInt64("line_total_cents"))
		}
		if item != nil {
			values["item"] = item.GetString("name")
		}
		if spec.Path != "bills" && spec.Path != "reimbursements" {
			// Laravel's bill Blade prints neither a line discount nor a markup.
			for _, adjustment := range []struct{ field, label string }{{"line_discount_cents", "Discount"}, {"line_markup_cents", "Markup"}} {
				if cents := line.GetInt64(adjustment.field); cents != 0 {
					values["description"] = strings.TrimSpace(values["description"] + "\n" + adjustment.label + " " + DocumentMoney(cents))
				}
			}
		}
		for _, tax := range []struct{ link, amount string }{{"tax_code", "line_tax_cents"}, {"secondary_tax_code", "secondary_tax_cents"}} {
			ref, err := printRelatedRecord(app, company, ledger.CollectionTaxCodes, line.GetString(tax.link))
			if err != nil {
				return err
			}
			if ref == nil {
				continue
			}
			values["tax"] = strings.TrimSpace(values["tax"] + " " + printTaxLabel(ref))
			amount := line.GetInt64(tax.amount)
			if amount == 0 {
				continue
			}
			total := taxTotals[ref.Id]
			if total == nil {
				total = &taxTotal{label: printTaxLabel(ref)}
				taxTotals[ref.Id] = total
				taxOrder = append(taxOrder, ref.Id)
			}
			total.cents += amount
			taxSum += amount
		}
		doc.AddLine(values)
	}
	doc.AddTotal("Subtotal", record.GetInt64("subtotal_cents"))
	if discount := record.GetInt64("document_discount_cents"); discount != 0 && spec.Path != "bills" && spec.Path != "reimbursements" {
		doc.AddTotal("Discount", -discount)
	}
	for _, id := range taxOrder {
		tax := taxTotals[id]
		doc.AddTotal(tax.label, tax.cents)
	}
	if other := record.GetInt64("tax_cents") - taxSum; other != 0 {
		doc.AddTotal("Tax", other)
	}
	return nil
}

var documentTaxPercentage = regexp.MustCompile(`(\d+(?:[.,]\d+)?)\s*%`)

func printTaxLabel(tax *core.Record) string {
	label := strings.TrimSpace(tax.GetString("name"))
	rate, err := strconv.ParseFloat(tax.GetString("rate"), 64)
	if err != nil {
		return label
	}
	for _, match := range documentTaxPercentage.FindAllStringSubmatch(label, -1) {
		if displayed, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", "."), 64); err == nil && displayed == rate {
			return label
		}
	}
	text := fmt.Sprintf("%.2f", rate)
	if shown, _ := strconv.ParseFloat(text, 64); shown != rate {
		text = DocumentQuantity(fmt.Sprintf("%.4f", rate))
	}
	return strings.TrimSpace(label + " " + text + "%")
}
