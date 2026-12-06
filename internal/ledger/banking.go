package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

var bankingAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionBanking},
	RequiredScopes: []string{"banking:write"},
}

// BankingLineInput is one deposit or cheque line (signed AmountCents allowed on
// deposits for bank fees/adjustments; positive on cheques).
type BankingLineInput struct {
	AccountID      int64  `json:"account_id"`
	ContactID      int64  `json:"contact_id,omitempty"`
	NewContactName string `json:"new_contact_name,omitempty"`
	Description    string `json:"description"`
	AmountCents    Cents  `json:"amount_cents"`
	TaxCents       Cents  `json:"tax_cents,omitempty"`
	SalesReceiptID int64  `json:"sales_receipt_id,omitempty"`
}

// DepositInput creates a draft bank deposit.
type DepositInput struct {
	BankAccountID int64              `json:"bank_account_id"`
	DepositNo     string             `json:"deposit_no"`
	DepositDate   string             `json:"deposit_date"`
	Memo          string             `json:"memo"`
	Lines         []BankingLineInput `json:"lines"`
}

// DepositResult is the projection of a bank deposit.
type DepositResult struct {
	ID             int64              `json:"id"`
	BankAccountID  int64              `json:"bank_account_id"`
	DepositNo      string             `json:"deposit_no"`
	DepositDate    string             `json:"deposit_date"`
	AmountCents    Cents              `json:"amount_cents"`
	Memo           string             `json:"memo"`
	Status         string             `json:"status"`
	JournalEntryID int64              `json:"journal_entry_id,omitempty"`
	Lines          []BankingLineInput `json:"lines"`
	Updated        string             `json:"updated"`
}

// ChequeInput creates a draft cheque (repeated cheque numbers are allowed).
type ChequeInput struct {
	BankAccountID  int64              `json:"bank_account_id"`
	PayeeContactID int64              `json:"payee_contact_id,omitempty"`
	NewPayeeName   string             `json:"new_payee_name,omitempty"`
	PayeeName      string             `json:"payee_name"`
	ChequeNo       string             `json:"cheque_no"`
	ChequeDate     string             `json:"cheque_date"`
	Memo           string             `json:"memo"`
	Lines          []BankingLineInput `json:"lines"`
}

// ChequeResult is the projection of a cheque.
type ChequeResult struct {
	ID             int64              `json:"id"`
	BankAccountID  int64              `json:"bank_account_id"`
	PayeeContactID int64              `json:"payee_contact_id,omitempty"`
	PayeeName      string             `json:"payee_name"`
	ChequeNo       string             `json:"cheque_no"`
	ChequeDate     string             `json:"cheque_date"`
	AmountCents    Cents              `json:"amount_cents"`
	Memo           string             `json:"memo"`
	Status         string             `json:"status"`
	JournalEntryID int64              `json:"journal_entry_id,omitempty"`
	Lines          []BankingLineInput `json:"lines"`
	Updated        string             `json:"updated"`
}

// AccountRegisterEntry is one posted movement on a GL/bank account with running balance.
type AccountRegisterEntry struct {
	JournalEntryID      int64                       `json:"journal_entry_id"`
	EntryNo             string                      `json:"entry_no"`
	EntryDate           string                      `json:"entry_date"`
	Memo                string                      `json:"memo"`
	SourceKind          string                      `json:"source_kind"`
	SourcePublicID      int64                       `json:"source_public_id,omitempty"`
	DebitCents          Cents                       `json:"debit_cents"`
	CreditCents         Cents                       `json:"credit_cents"`
	RunningBalanceCents Cents                       `json:"running_balance_cents"`
	Cleared             bool                        `json:"cleared"`
	UnsettledVoid       bool                        `json:"unsettled_void,omitempty"`
	AccountAmounts      *AccountRegisterLineAmounts `json:"account_amounts,omitempty"`
}

// AccountRegisterLineAmounts carries figures displayed for a foreign account.
type AccountRegisterLineAmounts struct {
	SignedCents         Cents `json:"signed_cents"`
	RunningBalanceCents Cents `json:"running_balance_cents"`
	Missing             bool  `json:"missing"`
}

// AccountRegisterCurrency carries a foreign register's statement currency and totals.
type AccountRegisterCurrency struct {
	Code                string `json:"code"`
	HomeCode            string `json:"home_code"`
	OpeningBalanceCents Cents  `json:"opening_balance_cents"`
	ClosingBalanceCents Cents  `json:"closing_balance_cents"`
	LedgerBalanceCents  Cents  `json:"ledger_balance_cents"`
	ClearedBalanceCents Cents  `json:"cleared_balance_cents"`
}

// AccountRegisterResult is a chronological register with opening & closing balance.
type AccountRegisterResult struct {
	AccountID           int64                    `json:"account_id"`
	AccountCode         string                   `json:"account_code"`
	AccountName         string                   `json:"account_name"`
	OpeningBalanceCents Cents                    `json:"opening_balance_cents"`
	ClosingBalanceCents Cents                    `json:"closing_balance_cents"`
	LedgerBalanceCents  Cents                    `json:"ledger_balance_cents"`
	ClearedBalanceCents Cents                    `json:"cleared_balance_cents"`
	Entries             []AccountRegisterEntry   `json:"entries"`
	AccountCurrency     *AccountRegisterCurrency `json:"account_currency,omitempty"`
}

// SaveDeposit creates a draft bank deposit and its lines.
func (s *Service) SaveDeposit(ctx context.Context, actor *access.Principal, companyID string, input DepositInput) (DepositResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return DepositResult{}, access.ErrInvalidActor
	}
	depDate, err := ParseDateOnly(strings.TrimSpace(input.DepositDate))
	if err != nil {
		return DepositResult{}, fmt.Errorf("%w: invalid deposit_date", ErrInvalidDocument)
	}
	if len(input.Lines) == 0 {
		return DepositResult{}, fmt.Errorf("%w: at least one deposit line is required", ErrInvalidDocument)
	}

	var out DepositResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankingAuthOptions)
		if err != nil {
			return err
		}
		bankAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.BankAccountID)
		if err != nil || bankAcc == nil {
			return fmt.Errorf("%w: bank_account %d not found", ErrInvalidDocument, input.BankAccountID)
		}

		var total Cents
		type resolvedLine struct {
			acc     *core.Record
			contact string
			receipt string
			input   BankingLineInput
		}
		resolved := make([]resolvedLine, 0, len(input.Lines))
		resultLines := make([]BankingLineInput, 0, len(input.Lines))
		seen := make(map[string]bool)
		for i, ln := range input.Lines {
			var receiptID string
			if ln.SalesReceiptID != 0 {
				receipt, err := findCompanyRecordByPublicID(txApp, CollectionSalesReceipts, tenant.Company.Id, ln.SalesReceiptID)
				if err != nil {
					return fmt.Errorf("%w: sales receipt %d cannot be found", ErrInvalidDocument, ln.SalesReceiptID)
				}
				if seen[receipt.Id] {
					return fmt.Errorf("%w: sales receipt %s appears twice on this deposit", ErrInvalidDocument, receipt.GetString("sales_receipt_no"))
				}
				seen[receipt.Id] = true
				if err := ensureSalesReceiptUndeposited(txApp, tenant.Company.Id, receipt); err != nil {
					return err
				}
				account, amount, err := salesReceiptDepositValue(txApp, tenant.Company.Id, receipt)
				if err != nil {
					return err
				}
				if (ln.AmountCents != 0 && ln.AmountCents != amount) || (ln.AccountID != 0 && ln.AccountID != account.GetInt64("public_id")) {
					return fmt.Errorf("%w: use the sales receipt's amount and Undeposited Funds account", ErrInvalidDocument)
				}
				if effectiveAccountCurrency(tenant.Company, bankAcc) != normalizedCompanyHomeCurrency(tenant.Company) {
					return fmt.Errorf("%w: select a home-currency bank account for Undeposited Funds", ErrInvalidDocument)
				}
				ln.AccountID, ln.AmountCents = account.GetInt64("public_id"), amount
				if ln.Description == "" {
					ln.Description = "Sales receipt " + receipt.GetString("sales_receipt_no")
				}
				receiptID = receipt.Id
			}
			if ln.AmountCents == 0 {
				return fmt.Errorf("%w: deposit line %d amount cannot be zero", ErrInvalidDocument, i+1)
			}
			acc, err := findCompanyAccount(txApp, tenant.Company.Id, ln.AccountID)
			if err != nil || acc == nil {
				return fmt.Errorf("%w: deposit line %d account %d not found", ErrInvalidDocument, i+1, ln.AccountID)
			}
			var contactID string
			if ln.ContactID > 0 {
				cRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, ln.ContactID)
				if err != nil {
					return err
				}
				contactID = cRec.Id
			}
			total, err = total.Add(ln.AmountCents)
			if err != nil {
				return fmt.Errorf("%w: deposit total overflow", ErrInvalidDocument)
			}
			resolved = append(resolved, resolvedLine{acc: acc, contact: contactID, receipt: receiptID, input: ln})
			resultLines = append(resultLines, ln)
		}
		// A negative net is money out (refunds larger than the receipts). Only a
		// zero total is refused, matching DepositPoster.
		if total == 0 {
			return fmt.Errorf("%w: net deposit total must not be zero", ErrInvalidDocument)
		}

		col, err := txApp.FindCollectionByNameOrId(CollectionDeposits)
		if err != nil {
			return err
		}
		pubID, err := NextSequence(txApp, "deposits.public_id")
		if err != nil {
			return err
		}
		depNo := strings.TrimSpace(input.DepositNo)
		if depNo == "" {
			seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":deposit_no")
			if err != nil {
				return err
			}
			depNo = fmt.Sprintf("DEP-%06d", seq)
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("bank_account", bankAcc.Id)
		rec.Set("deposit_no", depNo)
		rec.Set("deposit_date", string(depDate))
		rec.Set("amount_cents", int64(total))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		rec.Set("status", "draft")
		if err := saveObservedDraft(txApp, tenant, rec, "deposit"); err != nil {
			if isUniqueConstraintError(err) {
				return fmt.Errorf("%w: deposit_no %q already exists", ErrDocumentConflict, depNo)
			}
			return err
		}

		lineCol, err := txApp.FindCollectionByNameOrId(CollectionDepositLines)
		if err != nil {
			return err
		}
		for i, rl := range resolved {
			lPub, err := NextSequence(txApp, "deposit_lines.public_id")
			if err != nil {
				return err
			}
			lr := core.NewRecord(lineCol)
			lr.Set("public_id", lPub)
			lr.Set("company", tenant.Company.Id)
			lr.Set("deposit", rec.Id)
			lr.Set("sales_receipt", rl.receipt)
			lr.Set("account", rl.acc.Id)
			if rl.contact != "" {
				lr.Set("contact", rl.contact)
			}
			lr.Set("description", strings.TrimSpace(rl.input.Description))
			lr.Set("amount_cents", int64(rl.input.AmountCents))
			lr.Set("line_order", i)
			if err := txApp.Save(lr); err != nil {
				return err
			}
		}

		out = DepositResult{
			ID:            pubID,
			BankAccountID: input.BankAccountID,
			DepositNo:     depNo,
			DepositDate:   string(depDate),
			AmountCents:   total,
			Memo:          strings.TrimSpace(input.Memo),
			Status:        "draft",
			Lines:         resultLines,
			Updated:       rec.GetString("updated"),
		}
		return nil
	})
	if txErr != nil {
		return DepositResult{}, txErr
	}
	return out, nil
}

// PostDeposit posts a draft bank deposit (DR bank account, CR positive lines / DR negative fee lines).
func (s *Service) PostDeposit(ctx context.Context, actor *access.Principal, companyID string, depositPublicID int64) (DepositResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return DepositResult{}, access.ErrInvalidActor
	}
	var out DepositResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankingAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionDeposits, tenant.Company.Id, depositPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "draft" {
			return fmt.Errorf("%w: deposit %d is already %s", ErrDocumentConflict, depositPublicID, rec.GetString("status"))
		}
		jePubID, err := postDraftDepositInTx(ctx, txApp, tenant, rec)
		if err != nil {
			return err
		}
		out = DepositResult{
			ID:             int64(rec.GetFloat("public_id")),
			BankAccountID:  lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("bank_account")),
			DepositNo:      rec.GetString("deposit_no"),
			DepositDate:    rec.GetString("deposit_date"),
			AmountCents:    Cents(int64(rec.GetFloat("amount_cents"))),
			Memo:           rec.GetString("memo"),
			Status:         "posted",
			JournalEntryID: jePubID,
			Updated:        rec.GetString("updated"),
		}
		return nil
	})
	if txErr != nil {
		return DepositResult{}, txErr
	}
	return out, nil
}

// VoidDeposit voids a posted bank deposit by posting a reversing journal entry.
func (s *Service) VoidDeposit(ctx context.Context, actor *access.Principal, companyID string, depositPublicID int64) (DepositResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return DepositResult{}, access.ErrInvalidActor
	}
	var out DepositResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankingAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionDeposits, tenant.Company.Id, depositPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "posted" {
			return fmt.Errorf("%w: deposit %d cannot be voided in status %q", ErrDocumentConflict, depositPublicID, rec.GetString("status"))
		}
		if rec.GetBool("is_opening_balance") {
			if err := guardOpeningSourceLines(txApp, tenant.Company.Id, rec); err != nil {
				return err
			}
		}
		nowUTC := time.Now().UTC()
		if jeID := rec.GetString("journal_entry"); jeID != "" {
			if _, err := voidSubledgerJournalInTx(txApp, tenant, jeID, "Void deposit "+rec.GetString("deposit_no"), nowUTC); err != nil {
				return err
			}
		}
		rec.Set("status", "voided")
		stampDocumentVoid(rec, tenant, nowUTC)
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "deposit.voided", "deposit", rec.Id, map[string]any{
			"deposit_no": rec.GetString("deposit_no"),
		}); err != nil {
			return err
		}
		out = DepositResult{
			ID:            int64(rec.GetFloat("public_id")),
			BankAccountID: lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("bank_account")),
			DepositNo:     rec.GetString("deposit_no"),
			DepositDate:   rec.GetString("deposit_date"),
			AmountCents:   Cents(int64(rec.GetFloat("amount_cents"))),
			Memo:          rec.GetString("memo"),
			Status:        "voided",
			Updated:       rec.GetString("updated"),
		}
		return nil
	})
	if txErr != nil {
		return DepositResult{}, txErr
	}
	return out, nil
}

// SaveCheque creates a draft cheque (repeated cheque numbers are preserved).
func (s *Service) SaveCheque(ctx context.Context, actor *access.Principal, companyID string, input ChequeInput) (ChequeResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ChequeResult{}, access.ErrInvalidActor
	}
	chqDate, err := ParseDateOnly(strings.TrimSpace(input.ChequeDate))
	if err != nil {
		return ChequeResult{}, fmt.Errorf("%w: invalid cheque_date", ErrInvalidDocument)
	}
	if len(input.Lines) == 0 {
		return ChequeResult{}, fmt.Errorf("%w: at least one cheque line is required", ErrInvalidDocument)
	}

	var out ChequeResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankingAuthOptions)
		if err != nil {
			return err
		}
		bankAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.BankAccountID)
		if err != nil || bankAcc == nil {
			return fmt.Errorf("%w: bank_account %d not found", ErrInvalidDocument, input.BankAccountID)
		}
		var payeeContactID string
		payeeName := strings.TrimSpace(input.PayeeName)
		if strings.TrimSpace(input.NewPayeeName) != "" {
			created, err := createDocumentPayeeInTx(txApp, tenant, actor, input.NewPayeeName, input.PayeeContactID)
			if err != nil {
				return err
			}
			input.PayeeContactID = created.GetInt64("public_id")
			payeeName = created.GetString("display_name")
			if strings.TrimSpace(input.Memo) == "" {
				input.Memo = created.GetString("account_no")
			}
		}
		if input.PayeeContactID > 0 {
			cRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, input.PayeeContactID)
			if err != nil {
				return err
			}
			payeeContactID = cRec.Id
			if payeeName == "" {
				payeeName = cRec.GetString("display_name")
			}
		}

		var total Cents
		type resolvedLine struct {
			acc     *core.Record
			contact string
			input   BankingLineInput
		}
		resolved := make([]resolvedLine, 0, len(input.Lines))
		for i, ln := range input.Lines {
			if ln.AmountCents <= 0 || ln.TaxCents < 0 {
				return fmt.Errorf("%w: cheque line %d amount must be positive", ErrInvalidDocument, i+1)
			}
			acc, err := findCompanyAccount(txApp, tenant.Company.Id, ln.AccountID)
			if err != nil || acc == nil {
				return fmt.Errorf("%w: cheque line %d account %d not found", ErrInvalidDocument, i+1, ln.AccountID)
			}
			role, err := newDocumentLineContactRole(txApp, tenant, ln.AccountID, ln.ContactID, ln.NewContactName)
			if err != nil {
				return err
			}
			if role != nil {
				created, err := createDocumentContactInTx(txApp, tenant, actor, ln.NewContactName, ln.ContactID, *role)
				if err != nil {
					return err
				}
				ln.ContactID = created.GetInt64("public_id")
			}

			var contactID string
			if ln.ContactID > 0 {
				cRec, err := findCompanyContactByPublicID(txApp, tenant.Company.Id, ln.ContactID)
				if err != nil {
					return err
				}
				contactID = cRec.Id
			}
			lineTot, err := ln.AmountCents.Add(ln.TaxCents)
			if err != nil {
				return fmt.Errorf("%w: cheque line overflow", ErrInvalidDocument)
			}
			total, err = total.Add(lineTot)
			if err != nil {
				return fmt.Errorf("%w: cheque total overflow", ErrInvalidDocument)
			}
			resolved = append(resolved, resolvedLine{acc: acc, contact: contactID, input: ln})
		}

		col, err := txApp.FindCollectionByNameOrId(CollectionCheques)
		if err != nil {
			return err
		}
		pubID, err := NextSequence(txApp, "cheques.public_id")
		if err != nil {
			return err
		}
		chqNo := strings.TrimSpace(input.ChequeNo)
		if chqNo == "" {
			chqNo, err = NextChequeNumber(txApp, tenant.Company.Id, bankAcc.Id)
			if err != nil {
				return err
			}
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("bank_account", bankAcc.Id)
		if payeeContactID != "" {
			rec.Set("payee_contact", payeeContactID)
		}
		rec.Set("payee_name", payeeName)
		rec.Set("cheque_no", chqNo)
		rec.Set("cheque_date", string(chqDate))
		rec.Set("amount_cents", int64(total))
		rec.Set("memo", strings.TrimSpace(input.Memo))
		rec.Set("status", "draft")
		if err := saveObservedDraft(txApp, tenant, rec, "cheque"); err != nil {
			return err
		}

		lineCol, err := txApp.FindCollectionByNameOrId(CollectionChequeLines)
		if err != nil {
			return err
		}
		for i, rl := range resolved {
			lPub, err := NextSequence(txApp, "cheque_lines.public_id")
			if err != nil {
				return err
			}
			lr := core.NewRecord(lineCol)
			lr.Set("public_id", lPub)
			lr.Set("company", tenant.Company.Id)
			lr.Set("cheque", rec.Id)
			lr.Set("account", rl.acc.Id)
			if rl.contact != "" {
				lr.Set("contact", rl.contact)
			}
			lr.Set("description", strings.TrimSpace(rl.input.Description))
			lr.Set("amount_cents", int64(rl.input.AmountCents))
			lr.Set("tax_cents", int64(rl.input.TaxCents))
			lr.Set("line_order", i)
			if err := txApp.Save(lr); err != nil {
				return err
			}
		}

		out = ChequeResult{
			ID:             pubID,
			BankAccountID:  input.BankAccountID,
			PayeeContactID: input.PayeeContactID,
			PayeeName:      payeeName,
			ChequeNo:       chqNo,
			ChequeDate:     string(chqDate),
			AmountCents:    total,
			Memo:           strings.TrimSpace(input.Memo),
			Status:         "draft",
			Lines:          input.Lines,
			Updated:        rec.GetString("updated"),
		}
		return nil
	})
	if txErr != nil {
		return ChequeResult{}, txErr
	}
	return out, nil
}

// PostCheque posts a draft cheque (DR line accounts + DR tax, CR bank account).
func (s *Service) PostCheque(ctx context.Context, actor *access.Principal, companyID string, chequePublicID int64) (ChequeResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ChequeResult{}, access.ErrInvalidActor
	}
	var out ChequeResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankingAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCheques, tenant.Company.Id, chequePublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "draft" {
			return fmt.Errorf("%w: cheque %d is already %s", ErrDocumentConflict, chequePublicID, rec.GetString("status"))
		}
		jePubID, err := postDraftChequeInTx(ctx, txApp, tenant, rec)
		if err != nil {
			return err
		}
		out = ChequeResult{
			ID:             int64(rec.GetFloat("public_id")),
			BankAccountID:  lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("bank_account")),
			PayeeContactID: lookupRecordPublicID(txApp, CollectionContacts, rec.GetString("payee_contact")),
			PayeeName:      rec.GetString("payee_name"),
			ChequeNo:       rec.GetString("cheque_no"),
			ChequeDate:     rec.GetString("cheque_date"),
			AmountCents:    Cents(int64(rec.GetFloat("amount_cents"))),
			Memo:           rec.GetString("memo"),
			Status:         "posted",
			JournalEntryID: jePubID,
			Updated:        rec.GetString("updated"),
		}
		return nil
	})
	if txErr != nil {
		return ChequeResult{}, txErr
	}
	return out, nil
}

// VoidCheque voids a posted cheque on the company's current date.
func (s *Service) VoidCheque(ctx context.Context, actor *access.Principal, companyID string, chequePublicID int64) (ChequeResult, error) {
	return s.VoidChequeOn(ctx, actor, companyID, chequePublicID, "")
}

// VoidChequeOn voids a posted cheque. VoidDate, when supplied, is the reversal
// entry date (Laravel ChequePoster::void($cheque, $voidDate)); a blank date uses
// the company's current local date.
func (s *Service) VoidChequeOn(ctx context.Context, actor *access.Principal, companyID string, chequePublicID int64, voidDate string) (ChequeResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return ChequeResult{}, access.ErrInvalidActor
	}
	voidDay := DateOnly("")
	if strings.TrimSpace(voidDate) != "" {
		parsed, parseErr := ParseDateOnly(strings.TrimSpace(voidDate))
		if parseErr != nil {
			return ChequeResult{}, fmt.Errorf("%w: invalid void date", ErrInvalidDate)
		}
		voidDay = parsed
	}
	var out ChequeResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankingAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCheques, tenant.Company.Id, chequePublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "posted" {
			return fmt.Errorf("%w: cheque %d cannot be voided in status %q", ErrDocumentConflict, chequePublicID, rec.GetString("status"))
		}
		if rec.GetBool("is_opening_balance") {
			if err := guardOpeningSourceLines(txApp, tenant.Company.Id, rec); err != nil {
				return err
			}
		}
		nowUTC := time.Now().UTC()
		if voidDay == "" {
			voidDay = companyToday(tenant.Company, nowUTC)
		}
		if jeID := rec.GetString("journal_entry"); jeID != "" {
			if _, err := voidSubledgerJournalAtInTx(txApp, tenant, jeID, "Void cheque "+rec.GetString("cheque_no"), nowUTC, voidDay); err != nil {
				return err
			}
		}
		rec.Set("status", "voided")
		stampDocumentVoid(rec, tenant, nowUTC)
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "cheque.voided", "cheque", rec.Id, map[string]any{
			"cheque_no": rec.GetString("cheque_no"),
		}); err != nil {
			return err
		}
		out = ChequeResult{
			ID:            int64(rec.GetFloat("public_id")),
			BankAccountID: lookupRecordPublicID(txApp, CollectionAccounts, rec.GetString("bank_account")),
			PayeeName:     rec.GetString("payee_name"),
			ChequeNo:      rec.GetString("cheque_no"),
			ChequeDate:    rec.GetString("cheque_date"),
			AmountCents:   Cents(int64(rec.GetFloat("amount_cents"))),
			Memo:          rec.GetString("memo"),
			Status:        "voided",
			Updated:       rec.GetString("updated"),
		}
		return nil
	})
	if txErr != nil {
		return ChequeResult{}, txErr
	}
	return out, nil
}

// AccountRegister returns the posted ledger register with running balances for
// one company account between optional fromDate and toDate (inclusive).
func (s *Service) AccountRegister(ctx context.Context, actor *access.Principal, companyID string, accountPublicID int64, fromDate, toDate, sourceKind string) (AccountRegisterResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return AccountRegisterResult{}, access.ErrInvalidActor
	}
	if fromDate != "" {
		if _, err := ParseDateOnly(fromDate); err != nil {
			return AccountRegisterResult{}, err
		}
	}
	if toDate != "" {
		if _, err := ParseDateOnly(toDate); err != nil {
			return AccountRegisterResult{}, err
		}
	}

	var out AccountRegisterResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, access.CompanyAuthOptions{
			AllowedAudiences: []access.ActorKind{access.ActorStaff},
			AllSections:      []auth.Section{auth.SectionBanking},
		})
		if err != nil {
			return err
		}
		acc, err := findCompanyAccount(txApp, tenant.Company.Id, accountPublicID)
		if err != nil {
			return err
		}
		if acc == nil {
			return ErrAccountNotFound
		}
		// Banking alone reaches only bank and credit-card accounts. Laravel opens
		// any account here, which would show payroll and equity balances.
		if subtype := acc.GetString("subtype"); subtype != "bank" && subtype != "credit_card" &&
			!tenant.Principal.CanAccessSection(auth.SectionAccounting) {
			return ErrAccountNotFound
		}
		// Laravel's bank register counts money in as positive on every bank and
		// credit-card account, so a card that owes money is negative.
		isCreditNormal := acc.GetString("normal_balance") == normalBalanceCredit && acc.GetString("subtype") != "credit_card"

		var balances struct {
			Ledger  int64 `db:"ledger_balance"`
			Cleared int64 `db:"cleared_balance"`
		}
		if err := txApp.DB().NewQuery(`
			SELECT COALESCE(SUM(jl.debit_cents - jl.credit_cents), 0) AS ledger_balance,
			       COALESCE(SUM(CASE WHEN NULLIF(jl.cleared_at, '') IS NOT NULL
			                         THEN jl.debit_cents - jl.credit_cents ELSE 0 END), 0) AS cleared_balance
			FROM ` + CollectionJournalLines + ` jl
			JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry AND je.company = jl.company
			WHERE jl.company = {:company} AND jl.account = {:acc} AND je.is_posted = true
		`).Bind(dbx.Params{"company": tenant.Company.Id, "acc": acc.Id}).WithContext(ctx).One(&balances); err != nil {
			return err
		}
		if isCreditNormal {
			balances.Ledger = -balances.Ledger
			balances.Cleared = -balances.Cleared
		}

		var opening int64
		if fromDate != "" {
			var openRow struct {
				Debits  int64 `db:"debits"`
				Credits int64 `db:"credits"`
			}
			if err := txApp.DB().NewQuery(`
				SELECT COALESCE(SUM(jl.debit_cents), 0) AS debits, COALESCE(SUM(jl.credit_cents), 0) AS credits
				FROM ` + CollectionJournalLines + ` jl
				INNER JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry
				WHERE jl.company = {:company} AND jl.account = {:acc}
				  AND je.is_posted = true AND jl.entry_date < {:from}
			`).Bind(dbx.Params{"company": tenant.Company.Id, "acc": acc.Id, "from": fromDate}).WithContext(ctx).One(&openRow); err != nil {
				return err
			}
			if isCreditNormal {
				opening = openRow.Credits - openRow.Debits
			} else {
				opening = openRow.Debits - openRow.Credits
			}
		}

		homeCode := normalizedCompanyHomeCurrency(tenant.Company)
		accountCode := effectiveAccountCurrency(tenant.Company, acc)
		var accountCurrency *AccountRegisterCurrency
		var foreignLines map[int64]AccountRegisterLineAmounts
		if accountCode != homeCode {
			accountCurrency, foreignLines, err = foreignRegisterAmounts(ctx, txApp, tenant.Company.Id, acc.Id, accountCode, homeCode, fromDate, toDate)
			if err != nil {
				return err
			}
		}

		where := "jl.company = {:company} AND jl.account = {:acc} AND je.is_posted = true"
		params := dbx.Params{"company": tenant.Company.Id, "acc": acc.Id}
		switch strings.TrimSpace(sourceKind) {
		case "", "all":
		case "manual", "journal":
			where += " AND je.source_kind = ''"
		default:
			where += " AND je.source_kind = {:source}"
			params["source"] = strings.TrimSpace(sourceKind)
		}
		if fromDate != "" {
			where += " AND jl.entry_date >= {:from}"
			params["from"] = fromDate
		}
		if toDate != "" {
			where += " AND jl.entry_date <= {:to}"
			params["to"] = toDate
		}
		var rows []struct {
			LinePubID      int64  `db:"line_id"`
			VoidOriginal   string `db:"void_original"`
			VoidReversal   string `db:"void_reversal"`
			EntryPubID     int64  `db:"entry_id"`
			EntryNo        string `db:"entry_no"`
			EntryDate      string `db:"entry_date"`
			Memo           string `db:"memo"`
			SourceKind     string `db:"source_kind"`
			EntryRecordID  string `db:"entry_record_id"`
			SourcePublicID int64  `db:"source_public_id"`
			HasSource      bool   `db:"has_source_public_id"`
			Debit          int64  `db:"debit_cents"`
			Credit         int64  `db:"credit_cents"`
			Cleared        bool   `db:"cleared"`
		}
		if err := txApp.DB().NewQuery(`
			SELECT jl.public_id AS line_id, je.public_id AS entry_id,
			       CASE WHEN je.voided_at != '' AND je.reversed_by_entry != '' THEN je.id ELSE COALESCE(void_orig.id, '') END AS void_original,
			       CASE WHEN je.voided_at != '' AND je.reversed_by_entry != '' THEN je.reversed_by_entry WHEN void_orig.id IS NOT NULL THEN je.id ELSE '' END AS void_reversal, je.id AS entry_record_id, je.entry_no, jl.entry_date,
			       COALESCE(NULLIF(jl.memo, ''), je.memo) AS memo,
			       je.source_kind, je.source_public_id, je.has_source_public_id,
			       jl.debit_cents, jl.credit_cents, NULLIF(jl.cleared_at, '') IS NOT NULL AS cleared
			FROM ` + CollectionJournalLines + ` jl
			INNER JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry
			LEFT JOIN ` + CollectionJournalEntries + ` void_orig
			       ON void_orig.company = jl.company AND void_orig.voided_at != '' AND void_orig.reversed_by_entry = je.id
			WHERE je.company = jl.company AND ` + where + `
			ORDER BY jl.entry_date ASC, je.public_id ASC, jl.line_order ASC, jl.public_id ASC
		`).Bind(params).WithContext(ctx).All(&rows); err != nil {
			return err
		}

		running := opening
		entries := make([]AccountRegisterEntry, 0, len(rows))
		sourceIDs := map[string]int64{}
		settledPairs := map[string]bool{}
		for _, r := range rows {
			if isCreditNormal {
				running += r.Credit - r.Debit
			} else {
				running += r.Debit - r.Credit
			}
			sourcePublic := registerSourcePublicID(txApp, tenant.Company.Id, r.SourceKind, r.EntryRecordID, r.SourcePublicID, r.HasSource, sourceIDs)
			row := AccountRegisterEntry{
				JournalEntryID:      r.EntryPubID,
				EntryNo:             r.EntryNo,
				EntryDate:           r.EntryDate,
				Memo:                r.Memo,
				SourceKind:          r.SourceKind,
				SourcePublicID:      sourcePublic,
				DebitCents:          Cents(r.Debit),
				CreditCents:         Cents(r.Credit),
				RunningBalanceCents: Cents(running),
				Cleared:             r.Cleared,
			}
			if r.VoidOriginal != "" {
				settled, cached := settledPairs[r.VoidOriginal]
				if !cached {
					settled, err = isVoidPairSettledOnAccount(txApp, tenant.Company.Id, acc.Id, r.VoidOriginal, r.VoidReversal, nil)
					if err != nil {
						return err
					}
					settledPairs[r.VoidOriginal] = settled
				}
				row.UnsettledVoid = !settled
			}
			if amount, ok := foreignLines[r.LinePubID]; ok {
				row.AccountAmounts = &amount
			}
			entries = append(entries, row)
		}

		out = AccountRegisterResult{
			AccountID:           accountPublicID,
			AccountCode:         acc.GetString("code"),
			AccountName:         acc.GetString("name"),
			OpeningBalanceCents: Cents(opening),
			ClosingBalanceCents: Cents(running),
			LedgerBalanceCents:  Cents(balances.Ledger),
			ClearedBalanceCents: Cents(balances.Cleared),
			Entries:             entries,
			AccountCurrency:     accountCurrency,
		}
		return nil
	})
	if txErr != nil {
		return AccountRegisterResult{}, txErr
	}
	return out, nil
}

// foreignRegisterAmounts totals every posted line before the visible source and
// row filters. A line's running balance is always in posting-date, line-ID order.
func foreignRegisterAmounts(ctx context.Context, app core.App, company, account, currency, home, from, to string) (*AccountRegisterCurrency, map[int64]AccountRegisterLineAmounts, error) {
	var rows []struct {
		ID      int64  `db:"id"`
		Date    string `db:"entry_date"`
		Amount  int64  `db:"amount"`
		Missing bool   `db:"missing"`
		Cleared bool   `db:"cleared"`
	}
	if err := app.DB().NewQuery(`
		SELECT jl.public_id AS id, jl.entry_date,
		       jl.cleared_at != '' AS cleared,
		       CASE
		           WHEN UPPER(TRIM(jl.currency_code)) = {:currency} THEN jl.foreign_debit_cents - jl.foreign_credit_cents
		           WHEN jl.currency_code = '' AND (` + bankStatementFigureSQL + `) THEN jl.debit_cents - jl.credit_cents
		           ELSE 0
		       END AS amount,
		       CASE
		           WHEN UPPER(TRIM(jl.currency_code)) = {:currency} THEN 0
		           WHEN jl.currency_code = '' AND ((` + bankStatementFigureSQL + `) OR je.source_kind = 'currency_revaluation' OR EXISTS (
		               SELECT 1 FROM ` + CollectionJournalEntries + ` orig
		               WHERE orig.id = je.reverses_entry AND orig.company = je.company AND orig.source_kind = 'currency_revaluation'
		           )) THEN 0
		           ELSE 1
		       END AS missing
		FROM ` + CollectionJournalLines + ` jl
		JOIN ` + CollectionJournalEntries + ` je ON je.id = jl.journal_entry AND je.company = jl.company
		WHERE jl.company = {:company} AND jl.account = {:account} AND je.is_posted = true
		ORDER BY jl.entry_date, jl.public_id
	`).Bind(dbx.Params{"company": company, "account": account, "currency": currency}).WithContext(ctx).All(&rows); err != nil {
		return nil, nil, err
	}
	totals := &AccountRegisterCurrency{Code: currency, HomeCode: home}
	lines := make(map[int64]AccountRegisterLineAmounts)
	for _, row := range rows {
		amount := Cents(row.Amount)
		totals.LedgerBalanceCents += amount
		if row.Cleared {
			totals.ClearedBalanceCents += amount
		}
		if row.Date < from {
			totals.OpeningBalanceCents += amount
		}
		if to == "" || row.Date <= to {
			totals.ClosingBalanceCents += amount
			if row.Date >= from {
				lines[row.ID] = AccountRegisterLineAmounts{SignedCents: amount, RunningBalanceCents: totals.LedgerBalanceCents, Missing: row.Missing}
			}
		}
	}
	return totals, lines, nil
}

func registerSourcePublicID(txApp core.App, companyID, kind, journalRecordID string, stored int64, hasStored bool, cache map[string]int64) int64 {
	if hasStored && stored > 0 {
		return stored
	}
	journalRecordID = strings.TrimSpace(journalRecordID)
	kind = strings.TrimSpace(kind)
	collection := sourceDocumentCollection(kind)
	if journalRecordID == "" || collection == "" {
		return 0
	}
	key := kind + ":" + journalRecordID
	if id, ok := cache[key]; ok {
		return id
	}
	// Journal entries store source_kind and, when set, source_public_id.
	// Documents that only keep the journal on their own row are found from that link.
	rec, err := txApp.FindFirstRecordByFilter(
		collection,
		"company = {:company} && journal_entry = {:entry}",
		dbx.Params{"company": companyID, "entry": journalRecordID},
	)
	if err != nil || rec == nil || rec.GetString("company") != companyID || isRecordSoftDeleted(rec) {
		cache[key] = 0
		return 0
	}
	id := int64(rec.GetFloat("public_id"))
	cache[key] = id
	return id
}

func sourceDocumentCollection(kind string) string {
	switch kind {
	case "invoice":
		return CollectionInvoices
	case "credit_memo":
		return CollectionCreditMemos
	case "customer_receipt":
		return CollectionCustomerReceipts
	case salesReceiptSource:
		return CollectionSalesReceipts
	case "bill":
		return CollectionBills
	case "bill_payment":
		return CollectionBillPayments
	case "deposit":
		return CollectionDeposits
	case "cheque":
		return CollectionCheques
	case "transfer":
		return CollectionTransfers
	case "expense":
		return CollectionExpenses
	default:
		return ""
	}
}
