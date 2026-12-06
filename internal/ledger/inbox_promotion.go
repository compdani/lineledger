package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

// InboxBankMatchInput is a reviewed inbox document recorded directly against an
// imported bank/credit-card transaction. It mirrors Laravel's
// MatchInboxItemToStatementLine: the receipt becomes a posted expense paid from
// the line's own account, dated to the transaction, and the same journal entry
// clears the statement line. The source document stays attached by the caller.
type InboxBankMatchInput struct {
	StatementLineID int64              `json:"statement_line_id"`
	PayeeName       string             `json:"payee_name,omitempty"`
	PayeeContactID  *int64             `json:"payee_contact_id,omitempty"`
	Lines           []ExpenseLineInput `json:"lines"`
	IdempotencyKey  string             `json:"idempotency_key,omitempty"`
}

// InboxBankMatchResult is the posted expense plus the statement receipt fields.
type InboxBankMatchResult struct {
	Expense           ExpenseResult `json:"expense"`
	JournalEntryID    int64         `json:"journal_entry_id"`
	JournalEntryNo    string        `json:"journal_entry_no"`
	BankJournalLineID int64         `json:"bank_journal_line_id"`
	Replayed          bool          `json:"replayed,omitempty"`
}

const opInboxBankMatch = "inbox.bank_match"

func canonicalInboxBankMatchPayload(input InboxBankMatchInput) any {
	return struct {
		StatementLineID int64              `json:"statement_line_id"`
		PayeeName       string             `json:"payee_name"`
		PayeeContactID  *int64             `json:"payee_contact_id"`
		Lines           []ExpenseLineInput `json:"lines"`
	}{input.StatementLineID, input.PayeeName, input.PayeeContactID, input.Lines}
}

// MatchInboxBankLine saves and posts the expense and stamps the statement line in
// one transaction. The line's "already recorded" check and the idempotency
// receipt make the operation at most once, including under concurrency.
func (s *Service) MatchInboxBankLine(ctx context.Context, actor *access.Principal, companyID string, input InboxBankMatchInput) (InboxBankMatchResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return InboxBankMatchResult{}, access.ErrInvalidActor
	}
	if input.StatementLineID <= 0 {
		return InboxBankMatchResult{}, fmt.Errorf("%w: statement line is required", ErrInvalidDocument)
	}
	var out InboxBankMatchResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		out = InboxBankMatchResult{}
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, inboxPromotionAuthOptions)
		if err != nil {
			return err
		}
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[InboxBankMatchResult](
			txApp, tenant, opInboxBankMatch, input.IdempotencyKey, canonicalInboxBankMatchPayload(input),
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}

		lineRec, err := findCompanyRecordByPublicID(txApp, "bank_statement_lines", tenant.Company.Id, input.StatementLineID)
		if err != nil {
			return err
		}
		if strings.TrimSpace(lineRec.GetString("created_journal_entry")) != "" {
			return fmt.Errorf("%w: that bank transaction has already been recorded", ErrDocumentConflict)
		}
		accountID := lookupRecordPublicID(txApp, CollectionAccounts, lineRec.GetString("account"))
		if accountID == 0 {
			return fmt.Errorf("%w: the bank transaction has no account", ErrInvalidDocument)
		}
		txnDate := strings.TrimSpace(lineRec.GetString("txn_date"))
		if _, err := ParseDateOnly(txnDate); err != nil {
			return fmt.Errorf("%w: invalid bank transaction date", ErrInvalidDocument)
		}

		expenseInput := ExpenseInput{
			PaymentAccountID: accountID,
			ExpenseDate:      txnDate,
			PayeeContactID:   input.PayeeContactID,
			PayeeName:        input.PayeeName,
			CurrencyCode:     strings.ToUpper(strings.TrimSpace(lineRec.GetString("currency_code"))),
			Lines:            input.Lines,
			IdempotencyKey:   input.IdempotencyKey,
		}
		if err := validateExpenseInputStandalone(expenseInput); err != nil {
			return err
		}
		saveIn := expenseSaveInput{
			PaymentAccountID: expenseInput.PaymentAccountID,
			PaymentMethodID:  expenseInput.PaymentMethodID,
			Reference:        expenseInput.Reference,
			ExpenseDate:      expenseInput.ExpenseDate,
			PayeeContactID:   expenseInput.PayeeContactID,
			PayeeName:        expenseInput.PayeeName,
			Memo:             expenseInput.Memo,
			CurrencyCode:     expenseInput.CurrencyCode,
			FXRate:           expenseInput.FXRate,
			Lines:            make([]expenseLineSaveInput, 0, len(expenseInput.Lines)),
		}
		for _, ln := range expenseInput.Lines {
			saveIn.Lines = append(saveIn.Lines, expenseLineSaveInput{
				AccountID:                 ln.AccountID,
				Description:               ln.Description,
				AmountCents:               ln.AmountCents,
				TaxCodeID:                 ln.TaxCodeID,
				TaxOverrideCents:          ln.TaxOverrideCents,
				SecondaryTaxCodeID:        ln.SecondaryTaxCodeID,
				SecondaryTaxOverrideCents: ln.SecondaryTaxOverrideCents,
				AmountIncludesTax:         ln.AmountIncludesTax,
				ClassID:                   ln.ClassID,
				LocationID:                ln.LocationID,
				FundID:                    ln.FundID,
			})
		}
		expRec, lineRecs, err := saveExpenseInTx(txApp, tenant, saveIn, nil)
		if err != nil {
			return err
		}

		warnCheck, err := checkPeriodDates(tenant.Company, []DateOnly{DateOnly(txnDate)}, true)
		if err != nil {
			return err
		}
		nowUTC := time.Now().UTC()
		posted, err := postExpenseInTx(ctx, txApp, tenant, expRec, expensePostOptions{
			nowUTC:             nowUTC,
			warnCheck:          warnCheck,
			writeJournalOutbox: true,
		})
		if err != nil {
			return err
		}
		expRes, err := buildExpenseResultInTx(txApp, tenant.Company, expRec)
		if err != nil {
			return err
		}
		lineRec.Set("created_journal_entry", posted.JournalEntryRec.Id)
		lineRec.Set("matched_journal_line", posted.BankJournalLineRec.Id)
		lineRec.Set("match_status", StatementLineMatchStatusCreated)
		if err := txApp.Save(lineRec); err != nil {
			return err
		}
		auditPayload := map[string]any{
			"public_id":          expRes.ID,
			"expense_date":       expRes.ExpenseDate,
			"payee_name":         expRes.PayeeName,
			"amount_cents":       int64(expRes.AmountCents),
			"currency_code":      expRes.CurrencyCode,
			"payment_account_id": expRes.PaymentAccountID,
			"line_count":         len(lineRecs),
			"status":             expRes.Status,
			"statement_line_id":  input.StatementLineID,
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, auditActionExpenseCreated, auditResourceExpense, expRec.Id, auditPayload); err != nil {
			return err
		}
		out = InboxBankMatchResult{
			Expense:           expRes,
			JournalEntryID:    posted.JournalEntryPublicID,
			JournalEntryNo:    posted.JournalEntryNo,
			BankJournalLineID: posted.BankJournalLinePublicID,
		}
		if idemKey != "" {
			stored := out
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, opInboxBankMatch, idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return InboxBankMatchResult{}, err
	}
	return out, nil
}

// Verify statement line helper retained for the documents layer's duplicate
// check without exposing ledger record ids.
func (s *Service) BankLineRecorded(companyID string, publicID int64) (bool, error) {
	rec, err := s.app.FindFirstRecordByFilter("bank_statement_lines",
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": publicID})
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrDocumentNotFound
	}
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(rec.GetString("created_journal_entry")) != "", nil
}
