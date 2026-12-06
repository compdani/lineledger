package ledger

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/exports"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const OpeningBalanceCSVMaxBytes = 5 << 20

var errOpeningImportPreview = errors.New("opening balance import has no changes to commit")

type OpeningBalanceImportRow struct {
	Row    int    `json:"row"`
	Name   string `json:"name"`
	Action string `json:"action"`
	Amount int64  `json:"amount_cents"`
}

type OpeningBalanceImport struct {
	Rows   []OpeningBalanceImportRow `json:"rows"`
	Errors []quickbooks.Diagnostic   `json:"errors"`
}

type openingCSVPlan struct {
	step         string
	row          int
	command      OpeningBalanceCommand
	removeTarget *core.Record
}

func (s *Service) ImportOpeningBalances(ctx context.Context, actor *access.Principal, companyID, step string, file io.Reader, commit bool) (OpeningBalanceImport, error) {
	var result OpeningBalanceImport
	bytes, err := io.ReadAll(io.LimitReader(file, OpeningBalanceCSVMaxBytes+1))
	if err != nil {
		return result, err
	}
	if len(bytes) > OpeningBalanceCSVMaxBytes {
		return result, fmt.Errorf("%w: CSV exceeds 5 MB", ErrInvalidDocument)
	}
	source := strings.TrimPrefix(string(bytes), "\ufeff")
	err = s.openingBalanceTx(ctx, actor, companyID, func(tx core.App, tenant *access.AuthorizedTenant, state *core.Record) error {
		result = OpeningBalanceImport{Rows: []OpeningBalanceImportRow{}, Errors: []quickbooks.Diagnostic{}}
		if state.GetString("status") == "finalized" {
			return fmt.Errorf("%w: opening balances are finalized", ErrDocumentConflict)
		}
		if step == "inventory" || step == "fixed_assets" {
			if err := s.importOpeningExtras(ctx, tx, tenant, state, step, source, commit, &result); err != nil {
				return err
			}
			if !commit || len(result.Errors) != 0 {
				return errOpeningImportPreview
			}
			return nil
		}
		rows, err := parseOpeningCSV(step, source)
		if err != nil {
			result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: 0, Message: err.Error()})
			return errOpeningImportPreview
		}
		plans, err := planOpeningImport(ctx, tx, tenant, state, step, rows, &result)
		if err != nil {
			return err
		}
		if !commit || len(result.Errors) != 0 {
			return errOpeningImportPreview
		}
		for _, plan := range plans {
			if plan.removeTarget != nil {
				if err := tx.Delete(plan.removeTarget); err != nil {
					return err
				}
				continue
			}
			if err := saveOpeningBalanceCommand(ctx, tx, tenant, state, plan.step, plan.command); err != nil {
				return &openingImportAbort{plan.row, err}
			}
		}
		return applyOpeningBalanceQuietly(ctx, tx, tenant, state)
	})
	if errors.Is(err, errOpeningImportPreview) {
		return result, nil
	}
	var aborted *openingImportAbort
	if errors.As(err, &aborted) {
		result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: aborted.row, Message: aborted.Error()})
		return result, nil
	}
	return result, err
}

type openingImportAbort struct {
	row int
	err error
}

func (e *openingImportAbort) Error() string { return "Import aborted: " + e.err.Error() }
func (e *openingImportAbort) Unwrap() error { return e.err }

func parseOpeningCSV(step, source string) ([]map[string]string, error) {
	headers := exports.OpeningBalanceRequiredHeaders(step)
	if len(headers) == 0 {
		return nil, errors.New("Unknown opening balances template.")
	}
	reader := csv.NewReader(strings.NewReader(source))
	reader.FieldsPerRecord = -1
	record, err := reader.Read()
	if errors.Is(err, io.EOF) {
		return nil, errors.New("CSV file is empty.")
	}
	if err != nil {
		return nil, err
	}
	if len(record) > 128 {
		return nil, errors.New("CSV has too many columns.")
	}
	positions := make(map[string]int, len(record))
	for index, name := range record {
		positions[strings.ToLower(strings.TrimSpace(name))] = index
	}
	for _, name := range headers {
		if _, present := positions[name]; !present {
			return nil, fmt.Errorf("CSV is missing required column: %s.", name)
		}
	}
	rows := make([]map[string]string, 0)
	for index := 0; ; index++ {
		record, err := reader.Read()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, err
		}
		if err := boundedRowCount(index + 1); err != nil {
			return nil, err
		}
		row := make(map[string]string)
		for col, i := range positions {
			if i < len(record) {
				if value := strings.TrimSpace(record[i]); value != "" {
					row[col] = value
				}
			}
		}
		if len(row) != 0 {
			rows = append(rows, row)
		}
	}
}

var openingCSVNumber = regexp.MustCompile(`^[+-]?(?:[0-9]+(?:\.[0-9]*)?|\.[0-9]+)(?:[eE][+-]?[0-9]+)?$`)

func openingCSVCents(raw string) (int64, bool, error) {
	raw = strings.NewReplacer(",", "", "$", "", " ", "").Replace(raw)
	if !openingCSVNumber.MatchString(raw) {
		return 0, false, nil
	}
	if len(raw) > 128 {
		return 0, false, ErrAmountRange
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false, ErrAmountRange
	}
	if value == 0 {
		return 0, true, nil
	}
	rate, ok := new(big.Rat).SetString(raw)
	if !ok {
		return 0, false, ErrAmountRange
	}
	cents, err := Cents(100).scale(rate, RoundHalfAwayFromZero)
	return int64(cents), err == nil, err
}

func planOpeningImport(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record, step string, rows []map[string]string, result *OpeningBalanceImport) ([]openingCSVPlan, error) {
	company := tenant.Company.Id
	plans := make([]openingCSVPlan, 0, len(rows))
	accounts, err := loadCompanyActiveAccountsByCode(ctx, tx, company)
	if err != nil {
		return nil, err
	}
	seen := make(map[int64]bool)
	chequeKeys := make(map[string]bool)
	contactRows := make(map[string]*core.Record)
	if step == "customer_balances" || step == "vendor_balances" {
		role := "is_customer"
		if step == "vendor_balances" {
			role = "is_vendor"
		}
		contacts, err := tx.FindRecordsByFilter(CollectionContacts, "company = {:company} && deleted_at = '' && "+role+" = true", "public_id", 0, 0, dbx.Params{"company": company})
		if err != nil {
			return nil, err
		}
		for _, contact := range contacts {
			contactRows[contact.GetString("display_name")] = contact
		}
	}
	if step == "outstanding_cheques" {
		cheques, err := tx.FindRecordsByFilter(CollectionCheques, "company = {:company}", "", 0, 0, dbx.Params{"company": company})
		if err != nil {
			return nil, err
		}
		for _, cheque := range cheques {
			chequeKeys[cheque.GetString("bank_account")+":"+cheque.GetString("cheque_no")] = true
		}
	}
	for i, row := range rows {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		plan, preview, err := validateOpeningCSVRow(tenant.Company, step, i+2, row, accounts, contactRows, seen, chequeKeys)
		if err != nil {
			result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: i + 2, Message: err.Error()})
			continue
		}
		if preview.Action != "" {
			result.Rows = append(result.Rows, preview)
		}
		if plan.step != "" {
			plans = append(plans, plan)
		}
	}
	if step == "trial_balance" && len(result.Errors) == 0 {
		targets, err := openingBalanceTargets(tx, state)
		if err != nil {
			return nil, err
		}
		byID := make(map[string]*core.Record, len(accounts))
		for _, account := range accounts {
			byID[account.Id] = account
		}
		for _, target := range targets {
			acc := byID[target.GetString("account")]
			if acc != nil && seen[acc.GetInt64("public_id")] {
				continue
			}
			name := "Account target"
			if acc != nil {
				name = acc.GetString("code") + " — " + acc.GetString("name")
			}
			plans = append(plans, openingCSVPlan{removeTarget: target})
			result.Rows = append(result.Rows, OpeningBalanceImportRow{Name: name, Action: "remove"})
		}
	}
	return plans, nil
}

func validateOpeningCSVRow(company *core.Record, step string, line int, row map[string]string, accounts, contacts map[string]*core.Record, seen map[int64]bool, chequeKeys map[string]bool) (openingCSVPlan, OpeningBalanceImportRow, error) {
	plan := openingCSVPlan{row: line, command: OpeningBalanceCommand{Action: "save"}}
	preview := OpeningBalanceImportRow{Row: line, Action: "save"}
	cmd := &plan.command
	var err error
	switch step {
	case "trial_balance":
		code := row["account_code"]
		if code == "" {
			err = errors.New("account_code is required.")
			break
		}
		var debitErr, creditErr error
		cmd.Debit, _, debitErr = openingCSVCents(row["debit"])
		cmd.Credit, _, creditErr = openingCSVCents(row["credit"])
		if err = errors.Join(debitErr, creditErr); err != nil {
			break
		}
		if cmd.Debit == 0 && cmd.Credit == 0 {
			return openingCSVPlan{}, OpeningBalanceImportRow{}, nil
		}
		if cmd.Debit < 0 || cmd.Credit < 0 || (cmd.Debit != 0 && cmd.Credit != 0) {
			err = errors.New("Enter a positive amount on one side only.")
			break
		}
		acc := accounts[code]
		if acc == nil {
			err = fmt.Errorf("Account code %q not found.", code)
			break
		}
		plan.step, cmd.ID = "trial-balance", acc.GetInt64("public_id")
		preview.Name, preview.Amount = code+" — "+acc.GetString("name"), cmd.Debit-cmd.Credit
	case "customer_balances", "vendor_balances":
		plan.step = "receivables"
		field := "customer_display_name"
		if step == "vendor_balances" {
			plan.step, field = "payables", "vendor_display_name"
		}
		name := row[field]
		contact := contacts[name]
		var present bool
		cmd.Amount, present, err = openingCSVCents(row["balance"])
		if err != nil {
			break
		}
		if name == "" || !present {
			err = fmt.Errorf("%s and balance are required.", field)
		} else if contact == nil {
			err = fmt.Errorf("Contact %q not found.", name)
		} else if utf8.RuneCountInString(row["document_no"]) > 40 {
			err = errors.New("document_no is longer than 40 characters.")
		} else {
			cmd.ID, cmd.Number = contact.GetInt64("public_id"), row["document_no"]
			preview.Name, preview.Amount = name, cmd.Amount
		}
	case "outstanding_cheques", "deposits_in_transit":
		kind := openingBankKind(step == "outstanding_cheques")
		plan.step = kind.collection
		bank := accounts[row["bank_account_code"]]
		if bank == nil {
			err = fmt.Errorf("Bank account code %q not found.", row["bank_account_code"])
			break
		}
		cmd.BankID = bank.GetInt64("public_id")
		cmd.Date, cmd.Memo = row[kind.dateField()], row["memo"]
		cmd.Amount, _, err = openingCSVCents(row["amount"])
		if err != nil {
			break
		}
		cmd.Number, cmd.Name = row["cheque_no"], row["description"]
		if kind == openingCheque {
			cmd.Name = row["payee_name"]
		}
		if _, err = validateOpeningBankInput(company, kind, bank, *cmd); err != nil {
			break
		}
		preview.Name, preview.Amount = cmd.Name, cmd.Amount
		if kind == openingCheque {
			key := bank.Id + ":" + cmd.Number
			if chequeKeys[key] {
				preview.Action = "skip (exists)"
				return openingCSVPlan{}, preview, nil
			}
			chequeKeys[key] = true
		}
	}
	if err == nil && cmd.ID != 0 {
		if seen[cmd.ID] {
			err = fmt.Errorf("%s appears more than once.", preview.Name)
		}
		seen[cmd.ID] = true
	}
	return plan, preview, err
}

func (s *Service) importOpeningExtras(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, state *core.Record, step, source string, commit bool, result *OpeningBalanceImport) error {
	date := DateOnly(state.GetString("as_of_date"))
	if step == "inventory" {
		file, err := quickbooks.ParseInventoryOpening(strings.NewReader(source))
		if err != nil {
			result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: 0, Message: err.Error()})
			return nil
		}
		if err := boundedRowCount(len(file.Rows)); err != nil {
			return err
		}
		res, err := s.quickBooksInventoryOpeningInTx(ctx, tx, tenant.Principal, tenant.Company.Id, date, file, commit, true)
		result.Errors = append(result.Errors, res.Errors...)
		for _, row := range res.PreviewRows {
			result.Rows = append(result.Rows, OpeningBalanceImportRow{Row: row.Row, Name: row.SKU, Action: "create"})
		}
		if err != nil {
			return err
		}
	} else {
		file, err := quickbooks.ParseFixedAssets(strings.NewReader(source))
		if err != nil {
			result.Errors = append(result.Errors, quickbooks.Diagnostic{Row: 0, Message: err.Error()})
			return nil
		}
		if err := boundedRowCount(len(file.Rows)); err != nil {
			return err
		}
		res, err := s.quickBooksFixedAssetsInTx(ctx, tx, tenant.Principal, tenant.Company.Id, date, file, commit)
		result.Errors = append(result.Errors, res.Errors...)
		for _, row := range res.PreviewRows {
			result.Rows = append(result.Rows, OpeningBalanceImportRow{Row: row.Row, Name: row.Name, Action: "create"})
		}
		if err != nil {
			return err
		}
	}
	if commit && len(result.Errors) == 0 {
		return applyOpeningBalanceQuietly(ctx, tx, tenant, state)
	}
	return nil
}

const manualOpeningInventoryNotes = "Opening inventory balance"

func previouslyImportedOpeningStock(tx core.App, company, notes string) (map[string]bool, error) {
	var rows []struct {
		Item string `db:"item"`
	}
	err := tx.DB().NewQuery(`
		SELECT DISTINCT line.item FROM stock_adjustment_lines line
		JOIN stock_adjustments adjustment ON adjustment.id = line.stock_adjustment AND adjustment.company = line.company
		WHERE line.company = {:company} AND adjustment.reason = 'opening_balance'
		  AND adjustment.notes = {:notes} AND adjustment.posted_at != '' AND adjustment.voided_at = ''
	`).Bind(dbx.Params{"company": company, "notes": notes}).All(&rows)
	if err != nil {
		return nil, err
	}
	items := make(map[string]bool, len(rows))
	for _, row := range rows {
		items[row.Item] = true
	}
	return items, nil
}

func postManualOpeningStock(tx core.App, tenant *access.AuthorizedTenant, date DateOnly, equity *core.Record, planned []plannedInventoryLine) (int64, error) {
	lines := make([]StockAdjustmentLineInput, 0, len(planned))
	for _, line := range planned {
		cost := line.unit
		lines = append(lines, StockAdjustmentLineInput{ItemID: line.item.GetInt64("public_id"), QtyChange: line.qty, UnitCostCents: &cost})
	}
	adjustment, err := createAuthorizedStockAdjustment(tx, tenant, StockAdjustmentInput{
		AdjustmentDate: string(date), Reason: "opening_balance", Notes: manualOpeningInventoryNotes, Lines: lines,
	})
	if err != nil {
		return 0, err
	}
	_, err = postAuthorizedStockAdjustment(tx, tenant, adjustment.ID, equity.GetInt64("public_id"))
	return adjustment.ID, err
}
