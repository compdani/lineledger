package reporting

import (
	"database/sql"
	"errors"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/ledger"
)

// PayrollChequeDocument builds the printable payroll cheque Laravel's
// PrintPayrollChequeController renders with ChequePdfRenderer. Like Laravel it
// refuses a cheque without a number, prints no address, and puts the net pay on
// the cheque band with the earnings and deductions broken down on the stubs.
func PayrollChequeDocument(app core.App, company *core.Record, id int64) (DocumentPDF, string, error) {
	var doc DocumentPDF
	record, err := app.FindFirstRecordByFilter(ledger.CollectionPayrollCheques,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": company.Id, "id": id})
	if errors.Is(err, sql.ErrNoRows) {
		return doc, "", ledger.ErrDocumentNotFound
	}
	if err != nil {
		return doc, "", err
	}
	number := strings.TrimSpace(record.GetString("cheque_no"))
	if number == "" {
		return doc, "", ledger.ErrDocumentNotFound
	}
	doc = NewDocumentPDF(company, "Cheque", number)
	doc.Cheque = true
	doc.ChequeDate = record.GetString("cheque_date")
	doc.Date = DocumentDate(record.GetString("cheque_date"))
	doc.Recipient = record.GetString("payee_name")
	doc.RecipientLabel = "Pay to the order of"
	// Payroll cheques are handed over, not mailed; Laravel prints no address.
	doc.Address = nil
	if contact, err := app.FindRecordById(ledger.CollectionContacts, record.GetString("payee_contact")); err == nil {
		if doc.Recipient == "" {
			doc.Recipient = contact.GetString("display_name")
		}
	}
	if bank, err := app.FindRecordById(ledger.CollectionAccounts, record.GetString("bank_account")); err == nil {
		doc.ChequeBankName = bank.GetString("name")
		doc.AddDetail("Bank Account", strings.TrimSpace(bank.GetString("code")+" — "+bank.GetString("name")))
	}

	memo := "Payroll cheque " + number
	if item, err := app.FindRecordById(ledger.CollectionPayRunItems, record.GetString("pay_run_item")); err == nil {
		if run, err := app.FindRecordById(ledger.CollectionPayRuns, record.GetString("pay_run")); err == nil {
			if runNo := strings.TrimSpace(run.GetString("pay_run_no")); runNo != "" {
				memo = "Net pay " + runNo
			}
		}
		doc.Rows = payrollChequeStubRows(item)
	}
	doc.Notes = []string{memo}
	doc.AddTotal("Total", record.GetInt64("amount_cents"))
	filename := "payroll-cheque-" + DocumentFilenameCharacters.ReplaceAllString(number, "")
	return doc, filename, nil
}

// payrollChequeStubRows mirrors ChequePdfRenderer::dataForPayrollCheque: the
// run's earnings, the federal withholding, then the voluntary deductions.
// CPP, EI and provincial tax are Canadian and carry nothing in the US build.
func payrollChequeStubRows(item *core.Record) [][]string {
	rows := make([][]string, 0, 8)
	addEarning := func(name string, cents int64) {
		if cents != 0 {
			rows = append(rows, []string{name, "Earning", DocumentMoney(cents)})
		}
	}
	addDeduction := func(name string, cents int64) {
		if cents == 0 {
			return
		}
		if cents < 0 {
			cents = -cents
		}
		rows = append(rows, []string{name, "Deduction", "-" + DocumentMoney(cents)})
	}
	addEarning("Regular pay", item.GetInt64("regular_pay_cents"))
	addEarning("Vacation pay", item.GetInt64("vacation_pay_cents"))
	for _, field := range []string{"manual_earnings", "recurring_earnings"} {
		var earnings []ledger.PayrollManualEarning
		if err := item.UnmarshalJSONField(field, &earnings); err != nil {
			continue
		}
		for _, earning := range earnings {
			name := strings.TrimSpace(earning.Name)
			if name == "" {
				name = earning.Code
			}
			addEarning(name, int64(earning.AmountCents))
		}
	}
	addDeduction("Federal tax", item.GetInt64("tax_withheld_cents"))
	var deductions []ledger.PayrollRecurringAmount
	if err := item.UnmarshalJSONField("recurring_deductions", &deductions); err == nil {
		for _, deduction := range deductions {
			addDeduction(strings.TrimSpace(deduction.Name), int64(deduction.AmountCents))
		}
	}
	return rows
}
