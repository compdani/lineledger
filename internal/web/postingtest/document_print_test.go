package postingtest

import (
	"bytes"
	"compress/zlib"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/web"
)

// Covers the Laravel CrossTenantPrintAndDownloadTest, InvoicePrintTest,
// CreditMemoPrintTest, ReceiptPrintTest, BillPrintTest, ChequePrintTest,
// BillPaymentChequePrintTest, and CustomerStatementPrintTest fixtures.
func TestStaffDocumentPDFContentAndAccess(t *testing.T) {
	env := newPurchasingRouteEnv(t)
	env.company.Set("currency_code", "USD")
	env.company.Set("settings", map[string]any{
		"address_line1": "12 Juniper Avenue", "invoice_layout": "airy",
		"invoice_settings": map[string]any{"footer_message": "Thank you for your business."},
	})
	if err := env.app.Save(env.company); err != nil {
		t.Fatal(err)
	}
	const company = web.APIPrefix + "/companies/juniper-co"
	_, wrongSection := env.createStaffMember(env.company, "Other section", "accounting-only@example.test",
		auth.RoleCustom, []string{string(auth.SectionAccounting)})
	other := env.saveRecord("companies", map[string]any{
		"name": "Other LLC", "slug": "other", "active": true, "currency_code": "USD",
		"timezone": "UTC", "fiscal_year_start_month": 1, "setup_completed_at": time.Now().UTC(),
	})
	_, onlyOther := env.createStaffMember(other, "Foreign owner", "foreign@example.test", auth.RoleOwner, nil)
	env.saveRecord("company_members", map[string]any{
		"company": other.Id, "user": env.owner.Id, "role": string(auth.RoleCustom),
		"sections": []string{string(auth.SectionCustomers), string(auth.SectionVendors), string(auth.SectionBanking), string(auth.SectionEmployees)}, "active": true,
	})
	contact := env.saveRecord("contacts", map[string]any{
		"public_id": 100, "company": env.company.Id, "display_name": "Shoreline LLC",
		"is_customer": true, "is_vendor": true, "is_employee": true, "is_active": true,
		"billing_line1": "15 Market Street", "billing_city": "Austin", "billing_region": "TX",
	})
	bank := env.insertAccount(env.company, 101, "1000", "Operating Bank", "asset", "bank", "debit", "")
	cost := env.insertAccount(env.company, 102, "6000", "Materials", "expense", "expense", "debit", "")
	ar := env.insertAccount(env.company, 103, "1200", "Accounts Receivable", "asset", "accounts_receivable", "debit", "")
	method := env.saveRecord("payment_methods", map[string]any{
		"public_id": 104, "company": env.company.Id, "name": "Check", "is_active": true, "is_cheque": true,
	})
	terms := env.saveRecord("payment_terms", map[string]any{
		"public_id": 105, "company": env.company.Id, "name": "Net 30", "days": 30, "is_active": true,
	})
	taxPayable := env.insertAccount(env.company, 106, "2100", "Sales Tax Payable", "liability", "tax_payable", "credit", "")
	agency := env.saveRecord(ledger.CollectionTaxAgencies, map[string]any{
		"public_id": 107, "company": env.company.Id, "name": "State", "liability_account": taxPayable.Id, "is_active": true,
	})
	tax := env.saveRecord(ledger.CollectionTaxCodes, map[string]any{
		"public_id": 108, "company": env.company.Id, "code": "ST", "name": "State tax",
		"tax_agency": agency.Id, "rate": "8.8125", "applies_to": "both", "is_active": true,
	})
	type document struct {
		path, collection, no, date, line, parent, status string
	}
	documents := []document{
		{"invoices", "invoices", "invoice_no", "invoice_date", "invoice_lines", "invoice", "posted"},
		{"credit-memos", "credit_memos", "credit_memo_no", "credit_memo_date", "credit_memo_lines", "credit_memo", "draft"},
		{"estimates", "estimates", "estimate_no", "estimate_date", "estimate_lines", "estimate", "pending"},
		{"sales-orders", "sales_orders", "order_no", "order_date", "sales_order_lines", "sales_order", "open"},
		{"sales-receipts", "sales_receipts", "sales_receipt_no", "receipt_date", "sales_receipt_lines", "sales_receipt", "draft"},
		{"receipts", "customer_receipts", "receipt_no", "receipt_date", "receipt_applications", "customer_receipt", "draft"},
		{"bills", "bills", "bill_no", "bill_date", "bill_lines", "bill", "draft"},
		{"reimbursements", "bills", "bill_no", "bill_date", "bill_lines", "bill", "draft"},
		{"bill-payments", "bill_payments", "payment_no", "payment_date", "bill_payment_applications", "bill_payment", "draft"},
		{"purchase-orders", "purchase_orders", "po_no", "po_date", "purchase_order_lines", "purchase_order", "open"},
		{"vendor-credits", "vendor_credits", "vendor_credit_no", "vendor_credit_date", "vendor_credit_lines", "vendor_credit", "draft"},
		{"cheques", "cheques", "cheque_no", "cheque_date", "cheque_lines", "cheque", "draft"},
	}
	targetIDs := map[string]string{}
	for i, spec := range documents {
		id := int64(900 + i)
		number := "DOC-" + strconv.FormatInt(id, 10)
		t.Run(spec.path, func(t *testing.T) {
			fields := map[string]any{
				"public_id": id, "company": env.company.Id, "contact": contact.Id, spec.no: number,
				spec.date: "2026-05-01", "due_date": "2026-06-01", "status": spec.status, "terms": terms.Id,
				"subtotal_cents": 11345, "tax_cents": 1000, "total_cents": 12345,
				"amount_cents": 12345, "memo": "For installation", "bill_type": "vendor",
				"customer_message": "See you soon", "vendor_message": "See you soon",
				"deposit_to_account": bank.Id, "paid_from_account": bank.Id, "bank_account": bank.Id,
				"payment_type": "vendor", "payment_method": method.Id, "reference": "CHECK-100",
				"payee_contact": contact.Id, "payee_name": "Shoreline LLC", "payee_line1": "15 Market Street",
			}
			if spec.path == "reimbursements" {
				fields["bill_type"] = "employee_reimbursement"
			}
			doc := env.saveRecord(spec.collection, fields)
			if spec.path != "reimbursements" {
				targetIDs[spec.collection] = doc.Id
			}
			line := map[string]any{
				"public_id": id, "company": env.company.Id, spec.parent: doc.Id, "account": cost.Id,
				"description": "Install panel (A)", "quantity": "1.0000", "unit_price_cents": 11345,
				"line_subtotal_cents": 11345, "line_tax_cents": 1000, "line_total_cents": 12345,
				"amount_cents": 12345, "line_order": 0, "tax_code": tax.Id,
			}
			expectedLine := "Install panel (A)"
			switch spec.path {
			case "receipts":
				line["invoice"] = targetIDs["invoices"]
				expectedLine = "DOC-900"
			case "bill-payments":
				line["bill"] = targetIDs["bills"]
				expectedLine = "DOC-906"
			}
			env.saveRecord(spec.line, line)
			path := "/" + spec.path + "/" + strconv.FormatInt(id, 10) + "/print"
			env.doJSON(http.MethodGet, company+path, "", wrongSection, http.StatusForbidden)
			env.doJSON(http.MethodGet, company+path, "", onlyOther, http.StatusNotFound)
			env.doJSON(http.MethodGet, web.APIPrefix+"/companies/other"+path, "", env.ownerTok, http.StatusNotFound)
			result := env.doJSON(http.MethodGet, company+path, "", env.ownerTok, http.StatusOK)
			if spec.path == "cheques" {
				assertPrintedChequeText(t, result.Body.Bytes(), "For installation", "123.45", expectedLine, "Shoreline LLC")
			} else {
				assertPrintedText(t, result.Body.Bytes(), number, "123.45", expectedLine, "Shoreline LLC")
			}
			if spec.path != "cheques" {
				// The memo is internal. Only a sales receipt prints it.
				text := documentPDFText(t, result.Body.Bytes())
				if got, want := strings.Contains(text, "For installation"), spec.path == "sales-receipts"; got != want {
					t.Errorf("%s PDF prints the memo = %t, want %t", spec.path, got, want)
				}
				wantMessage := doc.Collection().Fields.GetByName("customer_message") != nil || doc.Collection().Fields.GetByName("vendor_message") != nil
				wantMessage = wantMessage && spec.path != "sales-receipts" && spec.path != "bills" && spec.path != "reimbursements"
				if got := strings.Contains(text, "See you soon"); got != wantMessage {
					t.Errorf("%s PDF prints the message = %t, want %t", spec.path, got, wantMessage)
				}
			}
			if spec.path == "invoices" {
				assertPrintedText(t, result.Body.Bytes(), "12 Juniper Avenue", "15 Market Street", "State tax 8.8125%", "10.00", "Terms Net 30", "Thank you for your business.")
			}
			if spec.path == "bill-payments" {
				env.doJSON(http.MethodGet, company+path+"-cheque", "", wrongSection, http.StatusForbidden)
				env.doJSON(http.MethodGet, company+path+"-cheque", "", onlyOther, http.StatusNotFound)
				cheque := env.doJSON(http.MethodGet, company+path+"-cheque", "", env.ownerTok, http.StatusOK)
				assertPrintedChequeText(t, cheque.Body.Bytes(), "DOC-906", "For installation", "123.45",
					"*****One Hundred Twenty-Three and 45/100", "Operating Bank", "5/1/2026")
				assertPrintedChequeField(t, cheque.Body.Bytes(), 72, 633.48, "Shoreline LLC")
				assertPrintedChequeField(t, cheque.Body.Bytes(), 495, 709.68, "2")
				assertPrintedChequeField(t, cheque.Body.Bytes(), 43.98, 490.68, "DOC-906")
				assertPrintedChequeField(t, cheque.Body.Bytes(), 234, 490.68, "For installation")
			}
		})
	}

	_, err := env.service.V1CreateJournalEntry(context.Background(), env.actor, env.company.Id, ledger.V1JournalSaveInput{
		Post: true, EntryDate: "2026-05-01", Memo: "For installation",
		Lines: []ledger.V1JournalLineInput{
			{AccountID: ar.GetInt64("public_id"), ContactID: contact.GetInt64("public_id"), DebitCents: 12345},
			{AccountID: cost.GetInt64("public_id"), CreditCents: 12345},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, mode := range []struct{ route, disposition, query, text string }{
		{"print", "inline", "as_of=2026-06-01", "DOC-900"},
		{"download", "attachment", "type=activity&start=2026-01-01&end=2026-06-01", "Opening Balance"},
	} {
		t.Run("statement-"+mode.route, func(t *testing.T) {
			path := "/customers/100/statement/" + mode.route + "?" + mode.query
			env.doJSON(http.MethodGet, company+path, "", wrongSection, http.StatusForbidden)
			env.doJSON(http.MethodGet, company+path, "", onlyOther, http.StatusNotFound)
			env.doJSON(http.MethodGet, web.APIPrefix+"/companies/other"+path, "", env.ownerTok, http.StatusNotFound)
			result := env.doJSON(http.MethodGet, company+path, "", env.ownerTok, http.StatusOK)
			if !strings.HasPrefix(result.Header().Get("Content-Disposition"), mode.disposition+";") {
				t.Fatal(result.Header())
			}
			assertPrintedText(t, result.Body.Bytes(), mode.text, "Customer Statement", "123.45")
			if strings.Contains(documentPDFText(t, result.Body.Bytes()), "For installation") {
				t.Fatal("customer statement PDF includes the internal memo")
			}
		})
	}

	member, err := env.app.FindFirstRecordByFilter("company_members", "company = {:company} && user = {:user}",
		dbx.Params{"company": env.company.Id, "user": env.owner.Id})
	if err != nil {
		t.Fatal(err)
	}
	member.Set("active", false)
	if err := env.app.Save(member); err != nil {
		t.Fatal(err)
	}
	env.doJSON(http.MethodGet, company+"/invoices/900/print", "", env.ownerTok, http.StatusNotFound)
}

var pdfTextOperation = regexp.MustCompile(`(?s)\(((?:\\.|[^\\)])*)\)\s*Tj`)

// Extract the Unicode text operands from fpdf's deflated page streams. Go
// UTF-8 fonts use two-byte CIDs equal to the UTF-16BE input code units.
func assertPrintedText(t *testing.T, pdf []byte, want ...string) {
	t.Helper()
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("response is not a PDF")
	}
	var extracted strings.Builder
	for _, chunk := range bytes.Split(pdf, []byte("\nstream\n"))[1:] {
		stream, _, _ := bytes.Cut(chunk, []byte("\nendstream"))
		z, err := zlib.NewReader(bytes.NewReader(stream))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(z)
		_ = z.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, operation := range pdfTextOperation.FindAllSubmatch(data, -1) {
			raw := pdfLiteralUnescape(operation[1])
			if len(raw)%2 != 0 {
				continue
			}
			codes := make([]uint16, len(raw)/2)
			for i := range codes {
				codes[i] = binary.BigEndian.Uint16(raw[i*2:])
			}
			extracted.WriteString(string(utf16.Decode(codes)))
			extracted.WriteByte(' ')
		}
	}
	normalized := strings.Join(strings.Fields(extracted.String()), " ")
	for _, value := range want {
		if !strings.Contains(normalized, value) {
			t.Errorf("PDF text does not contain %q: %q", value, normalized)
		}
	}
}

func pdfLiteralUnescape(value []byte) []byte {
	var out []byte
	for i := 0; i < len(value); i++ {
		c := value[i]
		if c == '\\' && i+1 < len(value) {
			i++
			c = value[i]
			switch c {
			case 'r':
				c = '\r'
			case 'n':
				c = '\n'
			}
		}
		out = append(out, c)
	}
	return out
}

// assertPrintedChequeField checks a text placement at an exact point
// coordinate in a cheque's single-byte Helvetica content stream.
func assertPrintedChequeField(t *testing.T, pdf []byte, x, y float64, text string) {
	t.Helper()
	var ops strings.Builder
	for _, chunk := range bytes.Split(pdf, []byte("\nstream\n"))[1:] {
		stream, _, _ := bytes.Cut(chunk, []byte("\nendstream"))
		z, err := zlib.NewReader(bytes.NewReader(stream))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(z)
		_ = z.Close()
		if err != nil {
			t.Fatal(err)
		}
		ops.Write(data)
	}
	want := fmt.Sprintf("BT %.2f %.2f Td (%s) Tj ET", x, y, text)
	if !strings.Contains(ops.String(), want) {
		t.Errorf("cheque PDF does not place %q at %.2f %.2f", text, x, y)
	}
}

func assertPrintedChequeText(t *testing.T, pdf []byte, want ...string) {
	t.Helper()
	if !bytes.HasPrefix(pdf, []byte("%PDF-")) {
		t.Fatal("response is not a PDF")
	}
	var extracted strings.Builder
	for _, chunk := range bytes.Split(pdf, []byte("\nstream\n"))[1:] {
		stream, _, _ := bytes.Cut(chunk, []byte("\nendstream"))
		z, err := zlib.NewReader(bytes.NewReader(stream))
		if err != nil {
			continue
		}
		data, err := io.ReadAll(z)
		_ = z.Close()
		if err != nil {
			t.Fatal(err)
		}
		for _, operation := range pdfTextOperation.FindAllSubmatch(data, -1) {
			extracted.Write(pdfLiteralUnescape(operation[1]))
			extracted.WriteByte(' ')
		}
	}
	normalized := strings.Join(strings.Fields(extracted.String()), " ")
	for _, value := range want {
		if !strings.Contains(normalized, value) {
			t.Errorf("cheque PDF text does not contain %q: %q", value, normalized)
		}
	}
}

// TestInvoicePDFPrintsPaymentSchedule proves the deposit/installment table
// prints when the invoice setting is on.
func TestInvoicePDFPrintsPaymentSchedule(t *testing.T) {
	env := newPagesEnv(t)
	body := `{"contact_id":7104,"invoice_no":"INV-PDF-SCHEDULE","invoice_date":"2026-06-01","due_date":"2026-06-30","lines":[{"account_id":7008,"description":"Work","quantity":"1","unit_price_cents":10000,"line_tax_cents":0}]}`
	status, data := env.do(t, http.MethodPost, env.base+"/invoices", body, env.ownerTok, http.StatusCreated)
	if status != http.StatusCreated {
		t.Fatalf("create invoice = %d %s", status, data)
	}
	var invoice struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(data, &invoice); err != nil {
		t.Fatal(err)
	}
	if status, data = env.do(t, http.MethodPut, fmt.Sprintf("%s/invoices/%d/payment-schedule", env.base, invoice.ID),
		`[{"label":"50% deposit","type":"percent","percent":"50","due_date":"2026-06-15"},{"label":"On completion","type":"fixed","amount_cents":5000}]`,
		env.ownerTok, http.StatusOK); status != http.StatusOK {
		t.Fatalf("save schedule = %d %s", status, data)
	}
	status, pdf := env.do(t, http.MethodGet, fmt.Sprintf("%s/invoices/%d/print", env.base, invoice.ID), "", env.ownerTok, http.StatusOK)
	if status != http.StatusOK {
		t.Fatalf("print invoice = %d %s", status, pdf)
	}
	assertPrintedText(t, pdf, "Payment Schedule", "50% deposit", "On completion", "Requested")
}
