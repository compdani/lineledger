package web

import (
	"bytes"
	"fmt"
	"net/http"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
	"github.com/compdani/lineledger/internal/ledger"
	"github.com/compdani/lineledger/internal/reporting"
	"github.com/xuri/excelize/v2"
)

type depositReceiptExportRow struct {
	Source   string `json:"source"`
	ID       int64  `json:"id"`
	Selected bool   `json:"selected"`
}

func exportDepositReceipts(e *core.RequestEvent, policy *access.Access) error {
	tenant, err := authorizeSectionRoute(e, policy, auth.SectionBanking)
	if err != nil {
		return err
	}
	format := e.Request.PathValue("format")
	contentTypes := map[string]string{
		"csv": "text/csv; charset=utf-8", "xlsx": "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "pdf": "application/pdf",
	}
	contentType, ok := contentTypes[format]
	if !ok {
		return e.NotFoundError("The requested export wasn't found.", nil)
	}
	var input struct {
		DepositID int64                     `json:"deposit_id"`
		BankID    int64                     `json:"bank_account_id"`
		Date      string                    `json:"date"`
		Rows      []depositReceiptExportRow `json:"rows"`
	}
	e.Request.Body = http.MaxBytesReader(e.Response, e.Request.Body, 8<<20)
	if err := decodeStrictJSON(e, &input); err != nil {
		return err
	}
	if input.Date == "" {
		input.Date = string(ledger.CompanyToday(tenant.Company))
	}
	if _, err := time.Parse(time.DateOnly, input.Date); err != nil {
		return e.BadRequestError("Enter a valid deposit date.", nil)
	}
	if input.DepositID != 0 {
		if _, err := findCompanyDocument(e, tenant, ledger.CollectionDeposits, input.DepositID); err != nil {
			return staffBankingError(e, err)
		}
	}
	bank := ""
	if input.BankID != 0 {
		account, err := findCompanyDocument(e, tenant, ledger.CollectionAccounts, input.BankID)
		if err != nil {
			return staffBankingError(e, err)
		}
		if account.GetString("subtype") != "bank" {
			return e.BadRequestError("Choose a bank account.", nil)
		}
		bank = account.GetString("code") + " — " + account.GetString("name")
	}
	options, err := ledger.DepositReceiptOptions(e.App, tenant.Company.Id, input.DepositID)
	if err != nil {
		return documentAPIError(e, err)
	}
	type receiptKey struct {
		source string
		id     int64
	}
	byID := make(map[receiptKey]ledger.DepositReceiptOption, len(options))
	for _, row := range options {
		byID[receiptKey{row.Source, row.ID}] = row
	}
	const title = "Undeposited receipts"
	columns := []reporting.Column{
		{Key: "selected", Label: "Selected", Type: reporting.Text},
		{Key: "date", Label: "Date", Type: reporting.Text},
		{Key: "number", Label: "Receipt #", Type: reporting.Text},
		{Key: "contact", Label: "From", Type: reporting.Text},
		{Key: "payment", Label: "Payment type", Type: reporting.Text},
		{Key: "reference", Label: "Ref", Type: reporting.Text},
		{Key: "amount", Label: "Amount", Type: reporting.Cents},
	}
	table := reporting.Table{Key: "receipts", Label: title, Columns: columns}
	doc := reporting.NewDocumentPDF(tenant.Company, title, "")
	doc.Date = input.Date
	doc.Columns = []reporting.DocumentColumn{
		{Label: "Selected", Weight: 1}, {Label: "Date", Weight: 1.3},
		{Label: "Receipt #", Weight: 1.5}, {Label: "From", Weight: 2.2},
		{Label: "Payment type", Weight: 1.6}, {Label: "Ref", Weight: 1.6},
		{Label: "Amount", Weight: 1.4, Numeric: true},
	}
	var total, selectedAmount ledger.Cents
	var selectedCount int
	for _, selection := range input.Rows {
		key := receiptKey{selection.Source, selection.ID}
		row, ok := byID[key]
		if !ok {
			return e.BadRequestError("A receipt is no longer available. Reload the picker and try again.", nil)
		}
		delete(byID, key)
		selected := "No"
		if selection.Selected {
			selected = "Yes"
			selectedCount++
			selectedAmount += row.Amount
		}
		total += row.Amount
		table.Rows = append(table.Rows, reporting.Row{Values: map[string]any{
			"selected": selected, "date": row.Date, "number": row.Number, "contact": row.Contact,
			"payment": row.PaymentMethod, "reference": row.Reference, "amount": row.Amount,
		}})
		doc.Rows = append(doc.Rows, []string{selected, row.Date, row.Number, row.Contact, row.PaymentMethod, row.Reference, reconciliationAmount(row.Amount)})
	}
	table.Totals = map[string]any{"selected": "", "reference": "TOTAL", "amount": total}
	doc.Rows = append(doc.Rows, []string{"", "", "", "", "", "TOTAL", reconciliationAmount(total)})
	summary := fmt.Sprintf("%d of %d selected · %s", selectedCount, len(input.Rows), reconciliationAmount(selectedAmount))
	if bank != "" {
		doc.AddDetail("Deposit to", bank)
	}
	doc.AddDetail("Selection", summary)
	var output bytes.Buffer
	switch format {
	case "csv":
		err = reporting.ExportCSV(&output, []reporting.Result{{Tables: []reporting.Table{table}}})
	case "xlsx":
		err = depositReceiptWorkbook(&output, table, bank, summary)
	case "pdf":
		err = reporting.PrintDocumentPDF(&output, doc)
	}
	if err != nil {
		return e.InternalServerError("Couldn't export the deposit receipts.", err)
	}
	e.Response.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="undeposited-receipts-%s.%s"`, input.Date, format))
	e.Response.Header().Set("X-Content-Type-Options", "nosniff")
	return e.Blob(http.StatusOK, contentType, output.Bytes())
}

func depositReceiptWorkbook(output *bytes.Buffer, table reporting.Table, bank, summary string) error {
	book := excelize.NewFile()
	defer book.Close()
	if err := book.SetSheetName("Sheet1", table.Label); err != nil {
		return err
	}
	stream, err := book.NewStreamWriter(table.Label)
	if err != nil {
		return err
	}
	for i, width := range []float64{12, 14, 18, 32, 18, 20, 16} {
		if err := stream.SetColWidth(i+1, i+1, width); err != nil {
			return err
		}
	}
	money, err := book.NewStyle(&excelize.Style{NumFmt: 4})
	if err != nil {
		return err
	}
	rowNumber := 0
	write := func(values ...any) error {
		rowNumber++
		return stream.SetRow(fmt.Sprintf("A%d", rowNumber), values)
	}
	if err := write(table.Label); err != nil {
		return err
	}
	if bank != "" {
		if err := write("Deposit to", reporting.SpreadsheetSafeText(bank)); err != nil {
			return err
		}
	}
	if err := write(summary); err != nil {
		return err
	}
	headers := make([]any, len(table.Columns))
	for i, column := range table.Columns {
		headers[i] = column.Label
	}
	if err := write(headers...); err != nil {
		return err
	}
	rows := append(table.Rows, reporting.Row{Values: table.Totals})
	for _, row := range rows {
		values := make([]any, len(table.Columns))
		for i, column := range table.Columns {
			switch value := row.Values[column.Key].(type) {
			case string:
				values[i] = reporting.SpreadsheetSafeText(value)
			case ledger.Cents:
				if value <= -1_000_000_000_000_000 || value >= 1_000_000_000_000_000 {
					values[i] = reconciliationAmount(value)
				} else {
					values[i] = excelize.Cell{StyleID: money, Value: float64(value) / 100}
				}
			}
		}
		if err := write(values...); err != nil {
			return err
		}
	}
	if err := stream.Flush(); err != nil {
		return err
	}
	return book.Write(output)
}
