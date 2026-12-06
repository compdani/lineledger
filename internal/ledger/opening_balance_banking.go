package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

type OpeningBalanceItem struct {
	ID       int64  `json:"id"`
	RecordID string `json:"record_id"`
	Kind     string `json:"kind"`
	BankID   int64  `json:"bank_id"`
	Date     string `json:"date"`
	Number   string `json:"number"`
	Name     string `json:"name"`
	Amount   int64  `json:"amount_cents"`
	Memo     string `json:"memo"`
}

func openingBankKind(cheque bool) openingDocumentKind {
	if cheque {
		return openingCheque
	}
	return openingDeposit
}

func openingBankDocument(tx core.App, company string, kind openingDocumentKind, id int64) (*core.Record, error) {
	doc, err := findCompanyRecordByPublicID(tx, kind.collection, company, id)
	if err != nil {
		return nil, err
	}
	if isRecordSoftDeleted(doc) || !doc.GetBool("is_opening_balance") || doc.GetString("status") != "posted" {
		return nil, ErrDocumentNotFound
	}
	return doc, nil
}

func validateOpeningBank(company, bank *core.Record) error {
	if bank == nil || bank.GetString("subtype") != "bank" || isRecordSoftDeleted(bank) {
		return fmt.Errorf("%w: choose a bank account", ErrInvalidDocument)
	}
	if effectiveAccountCurrency(company, bank) != normalizedCompanyHomeCurrency(company) {
		return fmt.Errorf("%w: foreign-currency bank accounts require a journal entry at the correct exchange rate", ErrInvalidDocument)
	}
	return nil
}

func validateOpeningBankInput(company *core.Record, kind openingDocumentKind, bank *core.Record, cmd OpeningBalanceCommand) (DateOnly, error) {
	if err := validateOpeningBank(company, bank); err != nil {
		return "", err
	}
	if cmd.Amount <= 0 || cmd.Amount > MaxSafeCents {
		return "", fmt.Errorf("%w: %s amount must be greater than zero and within the supported range", ErrInvalidDocument, kind.label)
	}
	if utf8.RuneCountInString(cmd.Name) > 255 || utf8.RuneCountInString(cmd.Memo) > 255 {
		return "", fmt.Errorf("%w: names and memos must be at most 255 characters", ErrInvalidDocument)
	}
	if kind == openingCheque && (strings.TrimSpace(cmd.Name) == "" || strings.TrimSpace(cmd.Number) == "" || utf8.RuneCountInString(cmd.Number) > 50) {
		return "", fmt.Errorf("%w: enter a payee and cheque number of at most 50 characters", ErrInvalidDocument)
	}
	date, err := ParseDateOnly(cmd.Date)
	if err != nil {
		return "", fmt.Errorf("%w: enter a valid %s date", ErrInvalidDocument, kind.label)
	}
	if err := enforceCompanyLockDate(company, date); err != nil {
		return "", err
	}
	return date, nil
}

func saveOpeningBalanceItem(ctx context.Context, tx core.App, tenant *access.AuthorizedTenant, cheque bool, cmd OpeningBalanceCommand) error {
	company := tenant.Company
	kind := openingBankKind(cheque)
	var doc *core.Record
	if cmd.ID != 0 {
		var err error
		doc, err = openingBankDocument(tx, company.Id, kind, cmd.ID)
		if err != nil {
			return err
		}
	}
	switch cmd.Action {
	case "remove":
		if doc == nil {
			return ErrDocumentNotFound
		}
		return voidOpeningDocument(ctx, tx, tenant, kind, doc, DateOnly(doc.GetString(kind.dateField())))
	case "save":
	default:
		return fmt.Errorf("%w: unknown outstanding item command", ErrInvalidDocument)
	}
	bank, err := findCompanyAccount(tx, company.Id, cmd.BankID)
	if err != nil {
		return err
	}
	date, err := validateOpeningBankInput(company, kind, bank, cmd)
	if err != nil {
		return err
	}
	creating := doc == nil
	var lines []*core.Record
	if creating {
		doc, err = newOpeningDocument(tx, company.Id, kind, date)
		if err != nil {
			return err
		}
		doc.Set("bank_account", bank.Id)
		if !cheque {
			if err := assignOpeningNumber(tx, company.Id, kind, doc, "", "OBD"); err != nil {
				return err
			}
		}
	} else {
		if bank.Id != doc.GetString("bank_account") {
			return fmt.Errorf("%w: remove and re-add an item to move it to another bank", ErrInvalidDocument)
		}
		if err := enforceCompanyLockDate(company, DateOnly(doc.GetString(kind.dateField()))); err != nil {
			return err
		}
		lines, err = loadDocLineRecords(tx, company.Id, kind.lines, kind.kind, doc.Id)
		if err != nil {
			return err
		}
	}
	memo := strings.TrimSpace(cmd.Memo)
	description := strings.TrimSpace(cmd.Name)
	if cheque {
		doc.Set("cheque_no", strings.TrimSpace(cmd.Number))
		doc.Set("payee_name", description)
		description = "Opening balance — outstanding cheque"
		if creating && memo == "" {
			memo = "Outstanding at conversion — carried over"
		}
	} else if creating {
		if description == "" {
			description = "Opening balance — deposit in transit"
		}
		if memo == "" {
			memo = "In transit at conversion — carried over"
		}
	}
	doc.Set(kind.dateField(), string(date))
	doc.Set("memo", memo)
	doc.Set("amount_cents", cmd.Amount)
	if err := saveObservedDraft(tx, tenant, doc, kind.kind); err != nil {
		return err
	}
	if creating {
		if err := createOpeningBankLine(tx, company.Id, kind, doc, description, cmd.Amount); err != nil {
			return err
		}
		if cheque {
			_, err = postDraftChequeInTx(ctx, tx, tenant, doc)
		} else {
			_, err = postDraftDepositInTx(ctx, tx, tenant, doc)
		}
		return err
	}
	for _, line := range lines {
		line.Set("amount_cents", cmd.Amount)
		if description != "" {
			line.Set("description", description)
		}
		if err := tx.Save(line); err != nil {
			return err
		}
	}
	if cheque {
		return repostChequeInTx(ctx, tx, tenant, doc)
	}
	return repostDepositInTx(ctx, tx, tenant, doc)
}

func createOpeningBankLine(tx core.App, company string, kind openingDocumentKind, doc *core.Record, description string, amount int64) error {
	obe, err := requireOpeningEquity(tx, company)
	if err != nil {
		return err
	}
	col, err := tx.FindCollectionByNameOrId(kind.lines)
	if err != nil {
		return err
	}
	id, err := NextSequence(tx, kind.lines+".public_id")
	if err != nil {
		return err
	}
	line := core.NewRecord(col)
	line.Set("public_id", id)
	line.Set("company", company)
	line.Set(kind.kind, doc.Id)
	line.Set("account", obe.Id)
	line.Set("description", description)
	line.Set("amount_cents", amount)
	return tx.Save(line)
}

// QuickBooks commits after a manual target would add the whole imported
// balance on top of an already maintained balance. The workspace may instead
// use previously imported balances as existing activity.
func guardQuickBooksManualTargets(tx core.App, company string) error {
	state, err := openingBalanceState(tx, company)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	rows, err := openingBalanceTargets(tx, state)
	if err != nil {
		return err
	}
	if len(rows) != 0 || state.GetString("journal_entry") != "" {
		return fmt.Errorf("%w: a manual opening trial balance already exists", ErrDocumentConflict)
	}
	return nil
}

func guardQuickBooksOpeningContact(tx core.App, company string, contact *core.Record, customer bool) error {
	positive, negative := openingContactKinds(customer)
	for _, kind := range []openingDocumentKind{positive, negative} {
		docs, err := openingDocuments(tx, company, kind, contact.Id)
		if err != nil {
			return err
		}
		for _, doc := range docs {
			_, err := tx.FindFirstRecordByFilter(CollectionJournalEntries,
				"id = {:id} && company = {:company} && opening_balance_state != ''",
				dbx.Params{"id": doc.GetString("journal_entry"), "company": company})
			if err == nil {
				return fmt.Errorf("%w: %s already has a manual opening balance", ErrDocumentConflict, contact.GetString("display_name"))
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
	}
	return nil
}
