package ledger

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"ganigeorgiev.com/pocketbase/pocketbase/tools/types"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/editlock"
)

const v1BankingMaxLines = 1000

// V1BankingFailure is a Laravel-visible deposit or cheque failure. Conflict
// selects HTTP 409; every other failure is HTTP 422.
type V1BankingFailure struct {
	Conflict bool
	Message  string
}

func (e *V1BankingFailure) Error() string { return e.Message }

// V1DepositLineInput is one v1 deposit line. A receipt line leaves AccountID
// at 0 and, when AmountSet is false, takes the receipt's own amount.
type V1DepositLineInput struct {
	CustomerReceiptID int64
	// SalesReceiptID batches a pay-now sales receipt parked in Undeposited
	// Funds. It is the staff form's receipt source; the REST v1 decoder leaves
	// it at 0 and keeps using CustomerReceiptID.
	SalesReceiptID int64
	AccountID      int64
	ContactID      int64
	Description    string
	AmountCents    Cents
	AmountSet      bool
	ClassID        int64
	LocationID     int64
	FundID         int64
}

// V1DepositSaveInput creates or replaces a deposit. Post is honored on create.
// A blank DepositNo is generated on create and left unchanged on update.
type V1DepositSaveInput struct {
	DepositID     int64
	Post          bool
	BankAccountID int64
	DepositNo     string
	DepositDate   string
	Memo          string
	Lines         []V1DepositLineInput
}

// V1ChequeAddress is the snapshotted payee mailing address. Present is false
// when the request omitted payee_address, which copies the payee contact's
// billing address.
type V1ChequeAddress struct {
	Present    bool
	Line1      string
	Line2      string
	City       string
	Region     string
	PostalCode string
	Country    string
}

// V1ChequeLineInput is one v1 cheque expense line. Tax is computed from the
// tax codes; Accounts Receivable and Payable lines drop tax.
type V1ChequeLineInput struct {
	AccountID                 int64
	ContactID                 int64
	NewContactName            string
	Description               string
	AmountCents               Cents
	TaxCodeID                 int64
	TaxOverrideCents          *Cents
	SecondaryTaxCodeID        int64
	SecondaryTaxOverrideCents *Cents
	ClassID                   int64
	LocationID                int64
	FundID                    int64
}

// V1ChequeSaveInput creates or replaces a cheque. Post is honored on create.
type V1ChequeSaveInput struct {
	ChequeID              int64
	Post                  bool
	BankAccountID         int64
	ChequeNo              string
	ChequeDate            string
	PayeeContactID        int64
	NewPayeeName          string
	PayeeName             string
	Memo                  string
	Address               V1ChequeAddress
	PayeeAddressWriteBack map[string]string
	Lines                 []V1ChequeLineInput
}

// V1BankingDeleteResult says whether DELETE voided a posted document or
// removed a draft.
type V1BankingDeleteResult struct {
	Voided bool
	ID     int64
}

func v1BankingAuth(scope string) access.CompanyAuthOptions {
	opts := bankingAuthOptions
	opts.RequiredScopes = []string{scope}
	return opts
}

// V1CreateDeposit saves a deposit and, unless the caller asked for a draft,
// posts it in the same transaction.
func (s *Service) V1CreateDeposit(ctx context.Context, actor *access.Principal, companyID string, input V1DepositSaveInput) (int64, error) {
	return s.v1BankingID(ctx, func(txApp core.App) (int64, error) {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("deposits:write"))
		if err != nil {
			return 0, err
		}
		return s.v1SaveDepositInTx(ctx, txApp, tenant, input, nil)
	})
}

// V1UpdateDeposit replaces a draft in place, or rebuilds the posted deposit's
// existing journal entry when it already has one.
func (s *Service) V1UpdateDeposit(ctx context.Context, actor *access.Principal, companyID string, input V1DepositSaveInput) (int64, error) {
	return s.v1BankingID(ctx, func(txApp core.App) (int64, error) {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("deposits:write"))
		if err != nil {
			return 0, err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionDeposits, tenant.Company.Id, input.DepositID)
		if err != nil {
			return 0, err
		}
		if rec.GetString("status") == "voided" {
			return 0, &V1BankingFailure{Conflict: true, Message: "A voided deposit cannot be edited."}
		}
		return s.v1SaveDepositInTx(ctx, txApp, tenant, input, rec)
	})
}

// V1PostDeposit posts a draft. A posted deposit is changed with update, which
// reposts the same journal entry.
func (s *Service) V1PostDeposit(ctx context.Context, actor *access.Principal, companyID string, depositID int64) (int64, error) {
	return s.v1BankingID(ctx, func(txApp core.App) (int64, error) {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("deposits:write"))
		if err != nil {
			return 0, err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionDeposits, tenant.Company.Id, depositID)
		if err != nil {
			return 0, err
		}
		switch {
		case rec.GetString("status") == "voided":
			return 0, &V1BankingFailure{Conflict: true, Message: "A voided deposit cannot be posted."}
		case strings.TrimSpace(rec.GetString("journal_entry")) != "":
			return 0, &V1BankingFailure{Conflict: true, Message: "Deposit is already posted; edit it with PATCH to change it."}
		}
		if _, err := postDraftDepositInTx(ctx, txApp, tenant, rec); err != nil {
			return 0, err
		}
		return depositID, nil
	})
}

// V1DeleteDeposit voids a posted deposit or hard-deletes a draft.
func (s *Service) V1DeleteDeposit(ctx context.Context, actor *access.Principal, companyID string, depositID int64) (V1BankingDeleteResult, error) {
	var out V1BankingDeleteResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("deposits:write"))
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionDeposits, tenant.Company.Id, depositID)
		if err != nil {
			return err
		}
		if rec.GetString("status") == "voided" {
			return &V1BankingFailure{Conflict: true, Message: "Deposit is already voided."}
		}
		out.ID = depositID
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := voidPostedDepositInTx(txApp, tenant, rec); err != nil {
				return err
			}
			out.Voided = true
			return nil
		}
		return deleteDraftBankDocument(txApp, tenant, rec, CollectionDepositLines, "deposit")
	})
	return out, err
}

// V1CreateCheque saves a cheque and posts it unless the caller asked for a draft.
func (s *Service) V1CreateCheque(ctx context.Context, actor *access.Principal, companyID string, input V1ChequeSaveInput) (int64, error) {
	return s.v1BankingID(ctx, func(txApp core.App) (int64, error) {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("cheques:write"))
		if err != nil {
			return 0, err
		}
		return s.v1SaveChequeInTx(ctx, txApp, tenant, actor, input, nil)
	})
}

// V1UpdateCheque replaces a draft, or reposts a posted cheque on its existing
// journal entry.
func (s *Service) V1UpdateCheque(ctx context.Context, actor *access.Principal, companyID string, input V1ChequeSaveInput) (int64, error) {
	return s.v1BankingID(ctx, func(txApp core.App) (int64, error) {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("cheques:write"))
		if err != nil {
			return 0, err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCheques, tenant.Company.Id, input.ChequeID)
		if err != nil {
			return 0, err
		}
		if err := ensureV1ChequeCanChange(rec); err != nil {
			return 0, err
		}
		if rec.GetString("status") == "voided" {
			return 0, &V1BankingFailure{Conflict: true, Message: "A voided cheque cannot be edited."}
		}
		return s.v1SaveChequeInTx(ctx, txApp, tenant, actor, input, rec)
	})
}

// V1PostCheque posts a draft cheque.
func (s *Service) V1PostCheque(ctx context.Context, actor *access.Principal, companyID string, chequeID int64) (int64, error) {
	return s.v1BankingID(ctx, func(txApp core.App) (int64, error) {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("cheques:write"))
		if err != nil {
			return 0, err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCheques, tenant.Company.Id, chequeID)
		if err != nil {
			return errID(err)
		}
		if err := ensureV1ChequeCanChange(rec); err != nil {
			return 0, err
		}
		switch {
		case rec.GetString("status") == "voided":
			return 0, &V1BankingFailure{Conflict: true, Message: "A voided cheque cannot be posted."}
		case strings.TrimSpace(rec.GetString("journal_entry")) != "":
			return 0, &V1BankingFailure{Conflict: true, Message: "Cheque is already posted; edit it with PATCH to change it."}
		}
		if _, err := postDraftChequeInTx(ctx, txApp, tenant, rec); err != nil {
			return 0, err
		}
		return chequeID, nil
	})
}

// V1DeleteCheque voids a posted cheque or hard-deletes a draft.
func (s *Service) V1DeleteCheque(ctx context.Context, actor *access.Principal, companyID string, chequeID int64) (V1BankingDeleteResult, error) {
	var out V1BankingDeleteResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, v1BankingAuth("cheques:write"))
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionCheques, tenant.Company.Id, chequeID)
		if err != nil {
			return err
		}
		if err := ensureV1ChequeCanChange(rec); err != nil {
			return err
		}
		if rec.GetString("status") == "voided" {
			return &V1BankingFailure{Conflict: true, Message: "Cheque is already voided."}
		}
		out.ID = chequeID
		if strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			if err := voidPostedChequeInTx(txApp, tenant, rec); err != nil {
				return err
			}
			out.Voided = true
			return nil
		}
		return softDeleteDraftCheque(txApp, tenant, rec)
	})
	return out, err
}

func ensureV1ChequeCanChange(rec *core.Record) error {
	for _, field := range []string{"credit_memo", "refunded_receipt", "from_invoice"} {
		if rec.GetString(field) != "" {
			return &V1BankingFailure{Conflict: true, Message: "Use the source transaction to change this linked cheque."}
		}
	}
	return nil
}

func errID(err error) (int64, error) { return 0, err }

func (s *Service) v1BankingID(ctx context.Context, fn func(txApp core.App) (int64, error)) (int64, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	var id int64
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		var txErr error
		id, txErr = fn(txApp)
		return txErr
	})
	return id, err
}

func (s *Service) v1SaveDepositInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, input V1DepositSaveInput, existing *core.Record) (int64, error) {
	depDate, err := ParseDateOnly(strings.TrimSpace(input.DepositDate))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid deposit_date", ErrInvalidDocument)
	}
	bank, err := requireV1BankAccount(txApp, tenant.Company.Id, input.BankAccountID)
	if err != nil {
		return 0, err
	}
	lines, total, err := resolveV1DepositLines(txApp, tenant.Company.Id, input.Lines, existing)
	if err != nil {
		return 0, err
	}
	wasPosted := existing != nil && strings.TrimSpace(existing.GetString("journal_entry")) != ""
	if (input.Post || wasPosted) && (len(lines) == 0 || total == 0) {
		return 0, &V1BankingFailure{Message: "A deposit needs at least one line and a total other than zero."}
	}

	col, err := txApp.FindCollectionByNameOrId(CollectionDeposits)
	if err != nil {
		return 0, err
	}
	rec := existing
	created := rec == nil
	if created {
		pubID, err := NextSequence(txApp, "deposits.public_id")
		if err != nil {
			return 0, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("status", "draft")
	}
	depNo := strings.TrimSpace(input.DepositNo)
	if depNo == "" {
		if created {
			seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":deposit_no")
			if err != nil {
				return 0, err
			}
			depNo = fmt.Sprintf("DEP-%06d", seq)
		} else {
			depNo = rec.GetString("deposit_no")
		}
	}
	rec.Set("bank_account", bank.Id)
	rec.Set("deposit_no", depNo)
	rec.Set("deposit_date", string(depDate))
	rec.Set("amount_cents", int64(total))
	rec.Set("memo", strings.TrimSpace(input.Memo))
	var saveErr error
	if wasPosted {
		saveErr = txApp.Save(rec)
	} else {
		saveErr = saveObservedDraft(txApp, tenant, rec, "deposit")
	}
	if err := saveErr; err != nil {
		if isUniqueConstraintError(err) {
			return 0, &V1FieldErrors{Fields: map[string][]string{
				"deposit_no": {"The deposit no has already been taken."},
			}}
		}
		return 0, err
	}
	if !created {
		if err := deleteOwnedLines(txApp, CollectionDepositLines, "deposit", tenant.Company.Id, rec.Id); err != nil {
			return 0, err
		}
	}
	if err := insertV1DepositLines(txApp, tenant.Company.Id, rec.Id, lines); err != nil {
		return 0, err
	}

	nowUTC := time.Now().UTC()
	pubID := int64(rec.GetFloat("public_id"))
	switch {
	case wasPosted:
		if err := repostDepositInTx(ctx, txApp, tenant, rec); err != nil {
			return 0, err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "deposit.reposted", "deposit", rec.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
			"deposit_no":       depNo, "amount_cents": int64(total), "deposit_date": string(depDate),
		}); err != nil {
			return 0, err
		}
	case created && input.Post:
		if _, err := postDraftDepositInTx(ctx, txApp, tenant, rec); err != nil {
			return 0, err
		}
	}
	return pubID, nil
}

func (s *Service) v1SaveChequeInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, actor *access.Principal, input V1ChequeSaveInput, existing *core.Record) (int64, error) {
	chqDate, err := ParseDateOnly(strings.TrimSpace(input.ChequeDate))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid cheque_date", ErrInvalidDocument)
	}
	bank, err := requireV1BankAccount(txApp, tenant.Company.Id, input.BankAccountID)
	if err != nil {
		return 0, err
	}
	if existing != nil && existing.GetString("journal_entry") != "" {
		if err := ensureSavedChequeTaxOpen(txApp, tenant.Company.Id, existing); err != nil {
			return 0, err
		}
	}
	if strings.TrimSpace(input.NewPayeeName) != "" {
		created, err := createDocumentPayeeInTx(txApp, tenant, actor, input.NewPayeeName, input.PayeeContactID)
		if err != nil {
			return 0, err
		}
		input.PayeeContactID = created.GetInt64("public_id")
		input.PayeeName = created.GetString("display_name")
		if strings.TrimSpace(input.Memo) == "" {
			input.Memo = created.GetString("account_no")
		}
	}
	payee, err := optionalV1Contact(txApp, tenant.Company.Id, input.PayeeContactID, "payee_contact_id")
	if err != nil {
		return 0, err
	}
	if len(input.PayeeAddressWriteBack) != 0 {
		if !tenant.Principal.IsStaff() {
			return 0, access.ErrAudienceForbidden
		}
		if payee == nil || strings.TrimSpace(input.NewPayeeName) != "" {
			return 0, fmt.Errorf("%w: select an existing payee to update their address", ErrInvalidDocument)
		}
		var permissionErr error
		customer, vendor, employee := payee.GetBool("is_customer"), payee.GetBool("is_vendor"), payee.GetBool("is_employee")
		if payee.GetBool("is_other_name") && !customer && !vendor && !employee {
			_, permissionErr = s.authorizer.AuthorizeInTx(txApp, tenant.Principal, tenant.Company.Id, otherNameAuthOptions)
		} else {
			permissionErr = authorizeContactRoles(s.authorizer, txApp, tenant.Principal, tenant.Company.Id, customer, vendor, employee)
		}
		if permissionErr != nil {
			return 0, permissionErr
		}
		if err := writeBackChequePayeeAddress(txApp, tenant, payee, input.PayeeAddressWriteBack); err != nil {
			return 0, err
		}
	}
	payeeName := strings.TrimSpace(input.PayeeName)
	if payeeName == "" && payee != nil {
		payeeName = payee.GetString("display_name")
	}
	if payeeName == "" && payee == nil {
		return 0, &V1FieldErrors{Fields: map[string][]string{
			"payee_name": {"The payee name field is required when payee contact id is not present."},
		}}
	}
	input.Lines = slices.Clone(input.Lines)
	for i := range input.Lines {
		line := &input.Lines[i]
		role, err := newDocumentLineContactRole(txApp, tenant, line.AccountID, line.ContactID, line.NewContactName)
		if err != nil {
			return 0, err
		}
		if role != nil && line.AmountCents > 0 {
			created, err := createDocumentContactInTx(txApp, tenant, actor, line.NewContactName, line.ContactID, *role)
			if err != nil {
				return 0, err
			}
			line.ContactID = created.GetInt64("public_id")
		} else if strings.TrimSpace(input.NewPayeeName) != "" && line.ContactID == 0 && payee != nil {
			account, err := findCompanyAccount(txApp, tenant.Company.Id, line.AccountID)
			if err != nil {
				return 0, err
			}
			if required := documentContactRoleForControlAccount(account); required != nil && payee.GetBool(required.field()) {
				line.ContactID = payee.GetInt64("public_id")
			}
		}
	}

	wasPosted := existing != nil && strings.TrimSpace(existing.GetString("journal_entry")) != ""
	lines, total, err := resolveV1ChequeLines(txApp, tenant.Company.Id, input.Lines, wasPosted || (existing == nil && input.Post))
	if err != nil {
		return 0, err
	}
	if (input.Post || wasPosted) && total <= 0 {
		return 0, &V1BankingFailure{Message: "Cheque has no lines or zero amount; cannot post."}
	}

	col, err := txApp.FindCollectionByNameOrId(CollectionCheques)
	if err != nil {
		return 0, err
	}
	rec := existing
	created := rec == nil
	if created {
		pubID, err := NextSequence(txApp, "cheques.public_id")
		if err != nil {
			return 0, err
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("status", "draft")
	}
	rec.Set("bank_account", bank.Id)
	if payee != nil {
		rec.Set("payee_contact", payee.Id)
	} else {
		rec.Set("payee_contact", "")
	}
	rec.Set("payee_name", payeeName)
	rec.Set("cheque_no", strings.TrimSpace(input.ChequeNo))
	rec.Set("cheque_date", string(chqDate))
	rec.Set("amount_cents", int64(total))
	rec.Set("memo", strings.TrimSpace(input.Memo))
	address := input.Address
	if strings.TrimSpace(input.NewPayeeName) != "" && address.Line1 == "" && address.Line2 == "" &&
		address.City == "" && address.Region == "" && address.PostalCode == "" && address.Country == "" {
		address.Present = false
	}
	applyChequePayeeAddress(rec, address, payee)
	var saveErr error
	if wasPosted {
		saveErr = txApp.Save(rec)
	} else {
		saveErr = saveObservedDraft(txApp, tenant, rec, "cheque")
	}
	if err := saveErr; err != nil {
		return 0, err
	}
	if !created {
		if err := deleteOwnedLines(txApp, CollectionChequeLines, "cheque", tenant.Company.Id, rec.Id); err != nil {
			return 0, err
		}
	}
	if err := insertV1ChequeLines(txApp, tenant.Company.Id, rec.Id, lines); err != nil {
		return 0, err
	}

	nowUTC := time.Now().UTC()
	pubID := int64(rec.GetFloat("public_id"))
	switch {
	case wasPosted:
		if err := repostChequeInTx(ctx, txApp, tenant, rec); err != nil {
			return 0, err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "cheque.reposted", "cheque", rec.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
			"cheque_no":        rec.GetString("cheque_no"), "amount_cents": int64(total),
		}); err != nil {
			return 0, err
		}
	case created && input.Post:
		if _, err := postDraftChequeInTx(ctx, txApp, tenant, rec); err != nil {
			return 0, err
		}
	}
	return pubID, nil
}

type storedDepositLine struct {
	account      *core.Record
	receipt      *core.Record
	salesReceipt *core.Record
	contact      *core.Record
	description  string
	amount       Cents
	class        string
	location     string
	fund         string
}

func resolveV1DepositLines(txApp core.App, companyID string, inputs []V1DepositLineInput, existing *core.Record) ([]storedDepositLine, Cents, error) {
	if len(inputs) == 0 || len(inputs) > v1BankingMaxLines {
		return nil, 0, fmt.Errorf("%w: a deposit needs between 1 and %d lines", ErrInvalidDocument, v1BankingMaxLines)
	}
	exceptID := ""
	if existing != nil {
		exceptID = existing.Id
	}
	seenReceipts := map[string]struct{}{}
	out := make([]storedDepositLine, 0, len(inputs))
	var total Cents
	for i, ln := range inputs {
		if ln.CustomerReceiptID > 0 {
			receipt, err := findCompanyRecordByPublicID(txApp, CollectionCustomerReceipts, companyID, ln.CustomerReceiptID)
			if err != nil {
				if errors.Is(err, ErrDocumentNotFound) {
					return nil, 0, &V1BankingFailure{Message: "That receipt could not be found."}
				}
				return nil, 0, err
			}
			if _, dup := seenReceipts[receipt.Id]; dup {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Receipt %s appears on this deposit more than once.", receipt.GetString("receipt_no"))}
			}
			seenReceipts[receipt.Id] = struct{}{}
			if receipt.GetString("status") != "posted" {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Receipt %s is not posted, so it can't be deposited.", receipt.GetString("receipt_no"))}
			}
			depTo, err := txApp.FindRecordById(CollectionAccounts, receipt.GetString("deposit_to_account"))
			if err != nil || depTo == nil || depTo.GetString("company") != companyID || depTo.GetString("subtype") != "undeposited_funds" {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Receipt %s was not received into Undeposited Funds, so it can't be deposited from there.", receipt.GetString("receipt_no"))}
			}
			held, err := depositHoldingReceipt(txApp, companyID, receipt.Id, exceptID)
			if err != nil {
				return nil, 0, err
			}
			if held != "" {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Receipt %s is already on deposit %s.", receipt.GetString("receipt_no"), held)}
			}
			amount := Cents(receipt.GetInt64("amount_cents"))
			if receipt.GetString("currency_code") != "" {
				amount = Cents(receipt.GetInt64("home_amount_cents"))
				if amount == 0 {
					return nil, 0, &V1BankingFailure{Message: "The receipt has no posted value in the home currency."}
				}
			}
			if ln.AmountSet && ln.AmountCents != amount {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Receipt %s is for %s, so it must be deposited for that amount.", receipt.GetString("receipt_no"), formatCentsDecimal(int64(amount)))}
			}
			desc := strings.TrimSpace(ln.Description)
			if desc == "" {
				desc = "Receipt " + receipt.GetString("receipt_no")
			}
			contact, err := optionalV1Contact(txApp, companyID, ln.ContactID, fmt.Sprintf("lines.%d.contact_id", i))
			if err != nil {
				return nil, 0, err
			}
			total, err = total.Add(amount)
			if err != nil {
				return nil, 0, fmt.Errorf("%w: deposit total overflow", ErrInvalidDocument)
			}
			out = append(out, storedDepositLine{receipt: receipt, contact: contact, description: desc, amount: amount})
			continue
		}
		if ln.SalesReceiptID > 0 {
			receipt, err := findCompanyRecordByPublicID(txApp, CollectionSalesReceipts, companyID, ln.SalesReceiptID)
			if err != nil {
				if errors.Is(err, ErrDocumentNotFound) {
					return nil, 0, &V1BankingFailure{Message: "That sales receipt could not be found."}
				}
				return nil, 0, err
			}
			if _, dup := seenReceipts["sales:"+receipt.Id]; dup {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Sales receipt %s appears on this deposit more than once.", receipt.GetString("sales_receipt_no"))}
			}
			seenReceipts["sales:"+receipt.Id] = struct{}{}
			account, amount, err := salesReceiptDepositValue(txApp, companyID, receipt)
			if err != nil {
				return nil, 0, err
			}
			if held, err := salesReceiptHoldingDeposit(txApp, companyID, receipt.Id, exceptID); err != nil {
				return nil, 0, err
			} else if held != "" {
				return nil, 0, &V1BankingFailure{Conflict: true, Message: fmt.Sprintf("Sales receipt %s is already on deposit %s.", receipt.GetString("sales_receipt_no"), held)}
			}
			if ln.AmountSet && ln.AmountCents != amount {
				return nil, 0, &V1BankingFailure{Message: fmt.Sprintf("Sales receipt %s is for %s, so it must be deposited for that amount.", receipt.GetString("sales_receipt_no"), formatCentsDecimal(int64(amount)))}
			}
			desc := strings.TrimSpace(ln.Description)
			if desc == "" {
				desc = "Sales receipt " + receipt.GetString("sales_receipt_no")
			}
			contact, err := optionalV1Contact(txApp, companyID, ln.ContactID, fmt.Sprintf("lines.%d.contact_id", i))
			if err != nil {
				return nil, 0, err
			}
			total, err = total.Add(amount)
			if err != nil {
				return nil, 0, fmt.Errorf("%w: deposit total overflow", ErrInvalidDocument)
			}
			out = append(out, storedDepositLine{account: account, salesReceipt: receipt, contact: contact, description: desc, amount: amount})
			continue
		}
		if ln.AccountID <= 0 {
			return nil, 0, &V1FieldErrors{Fields: map[string][]string{
				fmt.Sprintf("lines.%d", i): {"Each deposit line needs a customer_receipt_id or an account_id."},
			}}
		}
		if !ln.AmountSet || ln.AmountCents == 0 {
			return nil, 0, &V1FieldErrors{Fields: map[string][]string{
				fmt.Sprintf("lines.%d.amount_cents", i): {"Account deposit lines require an amount_cents."},
			}}
		}
		acc, err := findCompanyAccount(txApp, companyID, ln.AccountID)
		if err != nil {
			return nil, 0, err
		}
		if acc == nil {
			return nil, 0, &V1FieldErrors{Fields: map[string][]string{
				fmt.Sprintf("lines.%d.account_id", i): {"The selected account id is invalid."},
			}}
		}
		contact, err := optionalV1Contact(txApp, companyID, ln.ContactID, fmt.Sprintf("lines.%d.contact_id", i))
		if err != nil {
			return nil, 0, err
		}
		total, err = total.Add(ln.AmountCents)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: deposit total overflow", ErrInvalidDocument)
		}
		class, location, fund, err := resolveBankingDimensions(txApp, companyID, ln.ClassID, ln.LocationID, ln.FundID, i+1)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, storedDepositLine{account: acc, contact: contact, description: strings.TrimSpace(ln.Description), amount: ln.AmountCents, class: class, location: location, fund: fund})
	}
	return out, total, nil
}

type storedChequeLine struct {
	account           *core.Record
	contact           *core.Record
	tax               *core.Record
	secondary         *core.Record
	description       string
	amount            Cents
	taxCents          Cents
	secondaryTx       Cents
	taxOverride       *Cents
	secondaryOverride *Cents
	class             string
	location          string
	fund              string
}

func resolveV1ChequeLines(txApp core.App, companyID string, inputs []V1ChequeLineInput, requireContacts bool) ([]storedChequeLine, Cents, error) {
	if len(inputs) == 0 || len(inputs) > v1BankingMaxLines {
		return nil, 0, fmt.Errorf("%w: a cheque needs between 1 and %d lines", ErrInvalidDocument, v1BankingMaxLines)
	}
	out := make([]storedChequeLine, 0, len(inputs))
	var total Cents
	fields := map[string][]string{}
	for i, ln := range inputs {
		prefix := fmt.Sprintf("lines.%d.", i)
		if ln.AmountCents < 0 {
			return nil, 0, fmt.Errorf("%w: cheque line %d amount must be positive", ErrInvalidDocument, i+1)
		}
		acc, err := findCompanyAccount(txApp, companyID, ln.AccountID)
		if err != nil {
			return nil, 0, err
		}
		if acc == nil {
			fields[prefix+"account_id"] = []string{"The selected account id is invalid."}
			continue
		}
		contact, err := optionalV1Contact(txApp, companyID, ln.ContactID, prefix+"contact_id")
		if err != nil {
			var fieldErr *V1FieldErrors
			if errors.As(err, &fieldErr) {
				for k, v := range fieldErr.Fields {
					fields[k] = v
				}
				continue
			}
			return nil, 0, err
		}
		if requireContacts && ln.AmountCents != 0 {
			if msg := controlContactMessage(acc, contact); msg != "" {
				fields[prefix+"contact_id"] = []string{msg}
			}
		}
		excludesTax := acc.GetString("subtype") == "accounts_receivable" || acc.GetString("subtype") == "accounts_payable"
		var taxCode, secondary *core.Record
		var taxCents, secondaryCents Cents
		if !excludesTax {
			taxCode, err = optionalV1TaxCode(txApp, companyID, ln.TaxCodeID, prefix+"tax_code_id")
			if err != nil {
				return nil, 0, mergeFieldErr(fields, err)
			}
			secondary, err = optionalV1TaxCode(txApp, companyID, ln.SecondaryTaxCodeID, prefix+"secondary_tax_code_id")
			if err != nil {
				return nil, 0, mergeFieldErr(fields, err)
			}
			taxCents, err = chequeTaxFor(ln.AmountCents, taxCode)
			if err != nil {
				return nil, 0, err
			}
			if taxCode != nil && ln.TaxOverrideCents != nil {
				if *ln.TaxOverrideCents < 0 || int64(*ln.TaxOverrideCents) > MaxSafeCents {
					return nil, 0, fmt.Errorf("%w: cheque tax override is out of range", ErrInvalidDocument)
				}
				taxCents = *ln.TaxOverrideCents
			}
			secondaryCents, err = chequeTaxFor(ln.AmountCents, secondary)
			if err != nil {
				return nil, 0, err
			}
			if secondary != nil && ln.SecondaryTaxOverrideCents != nil {
				if *ln.SecondaryTaxOverrideCents < 0 || int64(*ln.SecondaryTaxOverrideCents) > MaxSafeCents {
					return nil, 0, fmt.Errorf("%w: cheque secondary tax override is out of range", ErrInvalidDocument)
				}
				secondaryCents = *ln.SecondaryTaxOverrideCents
			}
		}
		lineTotal, err := ln.AmountCents.Add(taxCents)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: cheque line overflow", ErrInvalidDocument)
		}
		lineTotal, err = lineTotal.Add(secondaryCents)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: cheque line overflow", ErrInvalidDocument)
		}
		total, err = total.Add(lineTotal)
		if err != nil {
			return nil, 0, fmt.Errorf("%w: cheque total overflow", ErrInvalidDocument)
		}
		class, location, fund, err := resolveBankingDimensions(txApp, companyID, ln.ClassID, ln.LocationID, ln.FundID, i+1)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, storedChequeLine{
			account: acc, contact: contact, tax: taxCode, secondary: secondary,
			description: strings.TrimSpace(ln.Description), amount: ln.AmountCents,
			taxCents: taxCents, secondaryTx: secondaryCents,
			taxOverride: ln.TaxOverrideCents, secondaryOverride: ln.SecondaryTaxOverrideCents,
			class: class, location: location, fund: fund,
		})
	}
	if len(fields) > 0 {
		return nil, 0, &V1FieldErrors{Fields: fields}
	}
	return out, total, nil
}

func mergeFieldErr(fields map[string][]string, err error) error {
	var fieldErr *V1FieldErrors
	if errors.As(err, &fieldErr) {
		for k, v := range fieldErr.Fields {
			fields[k] = v
		}
		return &V1FieldErrors{Fields: fields}
	}
	return err
}

func controlContactMessage(acc, contact *core.Record) string {
	switch acc.GetString("subtype") {
	case "accounts_receivable":
		if contact == nil || !contact.GetBool("is_customer") {
			return "Select a valid customer for the Accounts Receivable line."
		}
	case "accounts_payable":
		if contact == nil || !contact.GetBool("is_vendor") {
			return "Select a valid vendor for the Accounts Payable line."
		}
	}
	return ""
}

func chequeTaxFor(amount Cents, code *core.Record) (Cents, error) {
	if code == nil || amount == 0 {
		return 0, nil
	}
	rate := strings.TrimSpace(code.GetString("rate"))
	if rate == "" || rate == "0" {
		return 0, nil
	}
	scaled, err := amount.MultiplyDecimal(rate, RoundHalfAwayFromZero)
	if err != nil {
		return 0, err
	}
	return scaled.DivideDecimal("100", RoundHalfAwayFromZero)
}

func requireV1BankAccount(txApp core.App, companyID string, publicID int64) (*core.Record, error) {
	acc, err := findCompanyAccount(txApp, companyID, publicID)
	if err != nil {
		return nil, err
	}
	if acc == nil || acc.GetString("subtype") != "bank" {
		return nil, &V1FieldErrors{Fields: map[string][]string{
			"bank_account_id": {"The selected bank account id is invalid."},
		}}
	}
	return acc, nil
}

func optionalV1Contact(txApp core.App, companyID string, publicID int64, field string) (*core.Record, error) {
	if publicID <= 0 {
		return nil, nil
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionContacts, companyID, publicID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, selectedInvalid(field)
		}
		return nil, err
	}
	if strings.TrimSpace(rec.GetString("deleted_at")) != "" {
		return nil, selectedInvalid(field)
	}
	return rec, nil
}

func selectedInvalid(field string) error {
	label := field
	if i := strings.LastIndex(field, "."); i >= 0 {
		label = field[i+1:]
	}
	return &V1FieldErrors{Fields: map[string][]string{
		field: {"The selected " + strings.ReplaceAll(label, "_", " ") + " is invalid."},
	}}
}

func optionalV1TaxCode(txApp core.App, companyID string, publicID int64, field string) (*core.Record, error) {
	if publicID <= 0 {
		return nil, nil
	}
	rec, err := findCompanyRecordByPublicID(txApp, CollectionTaxCodes, companyID, publicID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, selectedInvalid(field)
		}
		return nil, err
	}
	return rec, nil
}

func depositHoldingReceipt(txApp core.App, companyID, receiptID, exceptDepositID string) (string, error) {
	var row struct {
		DepositNo string `db:"deposit_no"`
	}
	q := `
		SELECT d.deposit_no AS deposit_no
		FROM deposit_lines AS dl
		INNER JOIN deposits AS d ON d.id = dl.deposit AND d.company = dl.company
		WHERE dl.company = {:company}
		  AND dl.customer_receipt = {:receipt}
		  AND d.status != 'voided'
		  AND (d.deleted_at = '' OR d.deleted_at IS NULL)
	`
	params := dbx.Params{"company": companyID, "receipt": receiptID}
	if exceptDepositID != "" {
		q += ` AND d.id != {:self}`
		params["self"] = exceptDepositID
	}
	q += ` LIMIT 1`
	err := txApp.DB().NewQuery(q).Bind(params).One(&row)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return row.DepositNo, nil
}

func insertV1DepositLines(txApp core.App, companyID, depositID string, lines []storedDepositLine) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionDepositLines)
	if err != nil {
		return err
	}
	for i, ln := range lines {
		pubID, err := NextSequence(txApp, "deposit_lines.public_id")
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("deposit", depositID)
		if ln.account != nil {
			rec.Set("account", ln.account.Id)
		}
		if ln.receipt != nil {
			rec.Set("customer_receipt", ln.receipt.Id)
		}
		if ln.salesReceipt != nil {
			rec.Set("sales_receipt", ln.salesReceipt.Id)
		}
		if ln.contact != nil {
			rec.Set("contact", ln.contact.Id)
		}
		rec.Set("description", ln.description)
		rec.Set("amount_cents", int64(ln.amount))
		for _, dimension := range []struct {
			field string
			value string
		}{
			{"class", ln.class},
			{"location", ln.location},
			{"fund", ln.fund},
		} {
			if dimension.value != "" {
				rec.Set(dimension.field, dimension.value)
			}
		}
		rec.Set("line_order", i)
		if err := txApp.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func resolveBankingDimensions(txApp core.App, companyID string, classID, locationID, fundID int64, lineNumber int) (string, string, string, error) {
	var class, location, fund string
	for _, dimension := range []struct {
		input      int64
		collection string
		target     *string
	}{
		{classID, CollectionClassifications, &class},
		{locationID, CollectionLocations, &location},
		{fundID, CollectionFunds, &fund},
	} {
		if dimension.input == 0 {
			continue
		}
		if dimension.input < 0 || dimension.input > MaxSafeCents {
			return "", "", "", fmt.Errorf("%w: banking line %d has an invalid dimension", ErrInvalidDocument, lineNumber)
		}
		record, err := findCompanyRecordByPublicID(txApp, dimension.collection, companyID, dimension.input)
		if err != nil {
			return "", "", "", fmt.Errorf("%w: banking line %d has an invalid dimension", ErrInvalidDocument, lineNumber)
		}
		*dimension.target = record.Id
	}
	return class, location, fund, nil
}

func insertV1ChequeLines(txApp core.App, companyID, chequeID string, lines []storedChequeLine) error {
	col, err := txApp.FindCollectionByNameOrId(CollectionChequeLines)
	if err != nil {
		return err
	}
	for i, ln := range lines {
		pubID, err := NextSequence(txApp, "cheque_lines.public_id")
		if err != nil {
			return err
		}
		rec := core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", companyID)
		rec.Set("cheque", chequeID)
		rec.Set("account", ln.account.Id)
		if ln.contact != nil {
			rec.Set("contact", ln.contact.Id)
		}
		if ln.tax != nil {
			rec.Set("tax_code", ln.tax.Id)
		}
		if ln.secondary != nil {
			rec.Set("secondary_tax_code", ln.secondary.Id)
		}
		rec.Set("description", ln.description)
		rec.Set("amount_cents", int64(ln.amount))
		rec.Set("tax_cents", int64(ln.taxCents))
		rec.Set("secondary_tax_cents", int64(ln.secondaryTx))
		if ln.tax != nil && ln.taxOverride != nil {
			rec.Set("has_tax_override", true)
			rec.Set("tax_override_cents", int64(*ln.taxOverride))
		}
		if ln.secondary != nil && ln.secondaryOverride != nil {
			rec.Set("has_secondary_tax_override", true)
			rec.Set("secondary_tax_override_cents", int64(*ln.secondaryOverride))
		}
		for _, dimension := range []struct {
			field string
			value string
		}{
			{"class", ln.class},
			{"location", ln.location},
			{"fund", ln.fund},
		} {
			if dimension.value != "" {
				rec.Set(dimension.field, dimension.value)
			}
		}
		rec.Set("line_order", i)
		if err := txApp.Save(rec); err != nil {
			return err
		}
	}
	return nil
}

func writeBackChequePayeeAddress(txApp core.App, tenant *access.AuthorizedTenant, payee *core.Record, address map[string]string) error {
	locks := editlock.New(nil, nil)
	finish, err := locks.BeginStaffWrite(txApp, tenant.Principal.ActorID, tenant.Company.Id, editlock.ResourceContacts, payee.Id, "", "")
	if editlock.IsLocked(err) {
		// Another member's contact edit leaves the cheque's address independent.
		return nil
	}
	if err != nil {
		return err
	}
	changed := false
	for _, part := range []string{"line1", "line2", "city", "region", "postal_code", "country"} {
		raw, supplied := address[part]
		if !supplied {
			continue
		}
		value := strings.TrimSpace(raw)
		if part == "country" {
			value = strings.ToUpper(value)
			if value != "" && len(value) != 2 {
				return fmt.Errorf("%w: payee country must be a two-letter code", ErrInvalidDocument)
			}
		}
		field := "billing_" + part
		if value != payee.GetString(field) {
			payee.Set(field, value)
			changed = true
		}
	}
	if !changed {
		return nil
	}
	if err := SaveObservedModelUpdate(txApp, tenant, payee, "contact"); err != nil {
		return err
	}
	if finish != nil {
		return finish(txApp)
	}
	return nil
}

func applyChequePayeeAddress(rec *core.Record, address V1ChequeAddress, contact *core.Record) {
	part := func(explicit, billing string) string {
		if address.Present {
			return strings.TrimSpace(explicit)
		}
		if contact == nil {
			return ""
		}
		return strings.TrimSpace(contact.GetString(billing))
	}
	country := part(address.Country, "billing_country")
	if country != "" {
		country = strings.ToUpper(country)
	}
	// payee_country holds a two-letter code; a directory entry may hold a name.
	if len(country) != 2 {
		country = ""
	}
	rec.Set("payee_line1", part(address.Line1, "billing_line1"))
	rec.Set("payee_line2", part(address.Line2, "billing_line2"))
	rec.Set("payee_city", part(address.City, "billing_city"))
	rec.Set("payee_region", part(address.Region, "billing_region"))
	rec.Set("payee_postal_code", part(address.PostalCode, "billing_postal_code"))
	rec.Set("payee_country", country)
}

func deleteOwnedLines(txApp core.App, collection, parentField, companyID, parentID string) error {
	recs, err := txApp.FindRecordsByFilter(collection,
		"company = {:company} && "+parentField+" = {:parent}",
		"line_order,public_id", v1BankingMaxLines, 0,
		dbx.Params{"company": companyID, "parent": parentID})
	if err != nil {
		return err
	}
	for _, rec := range recs {
		if err := txApp.Delete(rec); err != nil {
			return err
		}
	}
	return nil
}

// softDeleteDraftCheque mirrors Cheque::delete(): the row is soft-deleted, so
// its number stays spent for nextChequeNumber()/duplicateChequeNoWarning().
func softDeleteDraftCheque(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	if err := WriteObservedDeletion(txApp, tenant, rec, "cheque"); err != nil {
		return err
	}
	rec.Set("deleted_at", types.NowDateTime())
	return txApp.Save(rec)
}

func deleteDraftBankDocument(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record, lineCollection, parentField string) error {
	if err := deleteOwnedLines(txApp, lineCollection, parentField, tenant.Company.Id, rec.Id); err != nil {
		return err
	}
	if err := WriteObservedDeletion(txApp, tenant, rec, parentField); err != nil {
		return err
	}
	return txApp.Delete(rec)
}

func postDraftDepositInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) (int64, error) {
	depDate, err := ParseDateOnly(rec.GetString("deposit_date"))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid deposit_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, depDate); err != nil {
		return 0, err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return 0, err
	}
	bankAcc := book.byID[rec.GetString("bank_account")]
	lineRecs, err := txApp.FindRecordsByFilter(CollectionDepositLines, "company = {:company} && deposit = {:dep}", "line_order,public_id", v1BankingMaxLines, 0, dbx.Params{"company": tenant.Company.Id, "dep": rec.Id})
	if err != nil {
		return 0, err
	}
	if err := validateSalesReceiptDepositLines(txApp, tenant.Company.Id, rec.Id, lineRecs); err != nil {
		return 0, err
	}
	total := int64(rec.GetFloat("amount_cents"))
	if total == 0 {
		return 0, &V1BankingFailure{Message: "A deposit needs at least one line and a total other than zero."}
	}
	jLines, fx, err := buildDepositJournalLines(txApp, tenant.Company, book, bankAcc, depDate, rec.GetString("memo"), total, lineRecs)
	if err != nil {
		return 0, err
	}
	nowUTC := time.Now().UTC()
	jeRec, jePubID, err := postSubledgerJournalInTx(txApp, tenant, depDate, "Deposit "+rec.GetString("deposit_no"), "deposit", rec.Id, jLines, nowUTC)
	if err != nil {
		return 0, err
	}
	if err := stampDepositJournalFX(txApp, tenant.Company.Id, jeRec.Id, fx); err != nil {
		return 0, err
	}
	rec.Set("status", "posted")
	rec.Set("journal_entry", jeRec.Id)
	rec.Set("posted_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return 0, err
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return 0, err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "deposit.posted", "deposit", rec.Id, map[string]any{
		"deposit_no": rec.GetString("deposit_no"), "amount_cents": total, "journal_id": jePubID,
	}); err != nil {
		return 0, err
	}
	return jePubID, nil
}

func postDraftChequeInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) (int64, error) {
	chqDate, err := ParseDateOnly(rec.GetString("cheque_date"))
	if err != nil {
		return 0, fmt.Errorf("%w: invalid cheque_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, chqDate); err != nil {
		return 0, err
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return 0, err
	}
	bankAcc := book.byID[rec.GetString("bank_account")]
	lineRecs, err := txApp.FindRecordsByFilter(CollectionChequeLines, "company = {:company} && cheque = {:chq}", "line_order,public_id", v1BankingMaxLines, 0, dbx.Params{"company": tenant.Company.Id, "chq": rec.Id})
	if err != nil {
		return 0, err
	}
	total := int64(rec.GetFloat("amount_cents"))
	if total <= 0 {
		return 0, &V1BankingFailure{Message: "Cheque has no lines or zero amount; cannot post."}
	}
	jLines, fx, err := buildChequeJournalLines(txApp, tenant.Company, book, bankAcc, chqDate, rec, lineRecs)
	if err != nil {
		return 0, err
	}
	if err := ensureChequeTaxOpen(txApp, tenant.Company.Id, string(chqDate), lineRecs); err != nil {
		return 0, err
	}
	nowUTC := time.Now().UTC()
	jeRec, jePubID, err := postSubledgerJournalInTx(txApp, tenant, chqDate, "Cheque "+rec.GetString("cheque_no"), "cheque", rec.Id, jLines, nowUTC)
	if err != nil {
		return 0, err
	}
	if err := stampBankingJournalFX(txApp, tenant.Company.Id, jeRec.Id, fx, "cheque"); err != nil {
		return 0, err
	}
	rec.Set("status", "posted")
	rec.Set("journal_entry", jeRec.Id)
	rec.Set("posted_at", nowUTC)
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return 0, err
	}
	if err := releaseJournalReconciliation(ctx, txApp, tenant, jeRec.Id, nowUTC); err != nil {
		return 0, err
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return 0, err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "cheque.posted", "cheque", rec.Id, map[string]any{
		"cheque_no": rec.GetString("cheque_no"), "amount_cents": total, "journal_id": jePubID,
	}); err != nil {
		return 0, err
	}
	return jePubID, nil
}

func repostDepositInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	if rec.GetBool("is_opening_balance") {
		if err := guardOpeningSourceLines(txApp, tenant.Company.Id, rec); err != nil {
			return err
		}
	}
	depDate, err := ParseDateOnly(rec.GetString("deposit_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid deposit_date", ErrInvalidDocument)
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	lineRecs, err := txApp.FindRecordsByFilter(CollectionDepositLines, "company = {:company} && deposit = {:dep}", "line_order,public_id", v1BankingMaxLines, 0, dbx.Params{"company": tenant.Company.Id, "dep": rec.Id})
	if err != nil {
		return err
	}
	total := int64(rec.GetFloat("amount_cents"))
	jLines, fx, err := buildDepositJournalLines(txApp, tenant.Company, book, book.byID[rec.GetString("bank_account")], depDate, rec.GetString("memo"), total, lineRecs)
	if err != nil {
		return err
	}
	journalID := rec.GetString("journal_entry")
	if err := rebuildSubledgerJournalInTx(txApp, tenant, journalID, depDate, "Deposit "+rec.GetString("deposit_no"), jLines); err != nil {
		return err
	}
	return stampDepositJournalFX(txApp, tenant.Company.Id, journalID, fx)
}

func repostChequeInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	if rec.GetBool("is_opening_balance") {
		if err := guardOpeningSourceLines(txApp, tenant.Company.Id, rec); err != nil {
			return err
		}
	}
	chqDate, err := ParseDateOnly(rec.GetString("cheque_date"))
	if err != nil {
		return fmt.Errorf("%w: invalid cheque_date", ErrInvalidDocument)
	}
	book, err := loadAccountBook(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return err
	}
	lineRecs, err := txApp.FindRecordsByFilter(CollectionChequeLines, "company = {:company} && cheque = {:chq}", "line_order,public_id", v1BankingMaxLines, 0, dbx.Params{"company": tenant.Company.Id, "chq": rec.Id})
	if err != nil {
		return err
	}
	if err := ensureChequeTaxOpen(txApp, tenant.Company.Id, string(chqDate), lineRecs); err != nil {
		return err
	}
	journalID := rec.GetString("journal_entry")
	jLines, fx, err := buildChequeJournalLines(txApp, tenant.Company, book, book.byID[rec.GetString("bank_account")], chqDate, rec, lineRecs)
	if err != nil {
		return err
	}
	if err := rebuildSubledgerJournalInTx(txApp, tenant, journalID, chqDate, "Cheque "+rec.GetString("cheque_no"), jLines); err != nil {
		return err
	}
	if err := stampBankingJournalFX(txApp, tenant.Company.Id, journalID, fx, "cheque"); err != nil {
		return err
	}
	return releaseJournalReconciliation(ctx, txApp, tenant, journalID, time.Now().UTC())
}

func voidPostedDepositInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	if rec.GetBool("is_opening_balance") {
		if err := guardOpeningSourceLines(txApp, tenant.Company.Id, rec); err != nil {
			return err
		}
	}
	nowUTC := time.Now().UTC()
	if jeID := rec.GetString("journal_entry"); jeID != "" {
		originalLines, err := loadJournalLines(txApp, tenant.Company.Id, jeID)
		if err != nil {
			return err
		}
		reversal, err := voidSubledgerJournalInTx(txApp, tenant, jeID, "Void deposit "+rec.GetString("deposit_no"), nowUTC)
		if err != nil {
			return err
		}
		if err := stampSwappedDepositFX(txApp, tenant.Company.Id, originalLines, reversal.Id); err != nil {
			return err
		}
	}
	rec.Set("status", "voided")
	stampDocumentVoid(rec, tenant, nowUTC)
	if err := txApp.Save(rec); err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, nowUTC, "deposit.voided", "deposit", rec.Id, map[string]any{
		"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
		"deposit_no":       rec.GetString("deposit_no"),
	})
}

func voidPostedChequeInTx(txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) error {
	if rec.GetBool("is_opening_balance") {
		if err := guardOpeningSourceLines(txApp, tenant.Company.Id, rec); err != nil {
			return err
		}
	}
	if err := ensureSavedChequeTaxOpen(txApp, tenant.Company.Id, rec); err != nil {
		return err
	}
	nowUTC := time.Now().UTC()
	if jeID := rec.GetString("journal_entry"); jeID != "" {
		originalLines, err := loadJournalLines(txApp, tenant.Company.Id, jeID)
		if err != nil {
			return err
		}
		reversal, err := voidSubledgerJournalInTx(txApp, tenant, jeID, "Void cheque "+rec.GetString("cheque_no"), nowUTC)
		if err != nil {
			return err
		}
		if err := stampSwappedBankingFX(txApp, tenant.Company.Id, originalLines, reversal.Id, "cheque"); err != nil {
			return err
		}
	}
	rec.Set("status", "voided")
	stampDocumentVoid(rec, tenant, nowUTC)
	if err := txApp.Save(rec); err != nil {
		return err
	}
	if err := releaseJournalReconciliation(context.Background(), txApp, tenant, rec.GetString("journal_entry"), nowUTC); err != nil {
		return err
	}
	return writeDocumentAuditRow(txApp, tenant, nowUTC, "cheque.voided", "cheque", rec.Id, map[string]any{
		"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
		"cheque_no":        rec.GetString("cheque_no"),
	})
}

func buildHomeDepositJournalLines(book *accountBook, bank *core.Record, bankMemo string, total int64, lineRecs []*core.Record) ([]subledgerJournalLine, error) {
	if bank == nil {
		return nil, fmt.Errorf("%w: bank_account missing", ErrInvalidDocument)
	}
	if total == 0 {
		return nil, &V1BankingFailure{Message: "A deposit needs at least one line and a total other than zero."}
	}
	debit, credit := total, int64(0)
	if total < 0 {
		debit, credit = 0, -total
	}
	lines := []subledgerJournalLine{{
		account: bank,
		debit:   debit,
		credit:  credit,
		memo:    bankMemo,
	}}
	var undep *core.Record
	for _, lr := range lineRecs {
		amt := int64(lr.GetFloat("amount_cents"))
		if amt == 0 {
			continue
		}
		var acc *core.Record
		if strings.TrimSpace(lr.GetString("customer_receipt")) != "" {
			if undep == nil {
				undep = undepositedFundsAccount(book)
			}
			acc = undep
			if acc == nil {
				return nil, fmt.Errorf("%w: missing undeposited funds account", ErrInvalidDocument)
			}
		} else {
			if book == nil {
				return nil, fmt.Errorf("%w: deposit line account missing", ErrInvalidDocument)
			}
			acc = book.byID[lr.GetString("account")]
			if acc == nil {
				return nil, fmt.Errorf("%w: deposit line account missing", ErrInvalidDocument)
			}
		}
		if amt > 0 {
			lines = append(lines, subledgerJournalLine{account: acc, credit: amt, memo: lr.GetString("description"), contact: lr.GetString("contact")})
		} else {
			lines = append(lines, subledgerJournalLine{account: acc, debit: -amt, memo: lr.GetString("description"), contact: lr.GetString("contact")})
		}
	}
	return lines, nil
}

func groupChequeTaxes(txApp core.App, book *accountBook, line *core.Record, tax, secondary int64, taxByAccount map[string]int64) (int64, error) {
	var expenseTax int64
	for _, part := range []struct {
		codeID string
		cents  int64
	}{
		{line.GetString("tax_code"), tax},
		{line.GetString("secondary_tax_code"), secondary},
	} {
		if part.cents == 0 {
			continue
		}

		var payable *core.Record
		if part.codeID == "" {
			// Existing staff cheques can carry tax without a tax-code relation.
			payable = book.systemBySubtype("tax_payable")
		} else {
			code, err := txApp.FindRecordById(CollectionTaxCodes, part.codeID)
			if err != nil || code.GetString("company") != line.GetString("company") {
				return 0, fmt.Errorf("%w: cheque tax code missing", ErrInvalidDocument)
			}
			if !code.GetBool("is_recoverable") {
				expenseTax += part.cents
				continue
			}
			agency, err := txApp.FindRecordById(CollectionTaxAgencies, code.GetString("tax_agency"))
			if err == nil && agency.GetString("company") == line.GetString("company") {
				payable = book.byID[agency.GetString("liability_account")]
			}
		}
		if payable == nil {
			return 0, &V1BankingFailure{Message: "A recoverable cheque tax needs a payable account."}
		}
		taxByAccount[payable.Id] += part.cents
	}
	return expenseTax, nil
}

func ensureSavedChequeTaxOpen(txApp core.App, companyID string, cheque *core.Record) error {
	lines, err := txApp.FindRecordsByFilter(CollectionChequeLines,
		"company = {:company} && cheque = {:cheque}", "", 0, 0,
		dbx.Params{"company": companyID, "cheque": cheque.Id})
	if err != nil {
		return err
	}
	return ensureChequeTaxOpen(txApp, companyID, cheque.GetString("cheque_date"), lines)
}

func ensureChequeTaxOpen(txApp core.App, companyID, entryDate string, lines []*core.Record) error {
	seen := map[string]struct{}{}
	for _, ln := range lines {
		for _, field := range []string{"tax_code", "secondary_tax_code"} {
			id := strings.TrimSpace(ln.GetString(field))
			if id == "" {
				continue
			}
			if _, ok := seen[id]; ok {
				continue
			}
			seen[id] = struct{}{}
			code, err := txApp.FindRecordById(CollectionTaxCodes, id)
			if err != nil {
				return fmt.Errorf("%w: cheque tax code missing", ErrInvalidDocument)
			}
			covered, err := filedReturnCoversDate(txApp, companyID, code.GetString("tax_agency"), entryDate)
			if err != nil {
				return err
			}
			if covered {
				return ErrTaxPeriodFiled
			}
		}
	}
	return nil
}

func undepositedFundsAccount(book *accountBook) *core.Record {
	if book == nil {
		return nil
	}
	if acc := book.systemBySubtype("undeposited_funds"); acc != nil {
		return acc
	}
	var found *core.Record
	for _, rec := range book.byID {
		if rec.GetString("subtype") != "undeposited_funds" || !rec.GetBool("is_active") {
			continue
		}
		if found == nil || rec.GetString("code") < found.GetString("code") {
			found = rec
		}
	}
	return found
}

func rebuildSubledgerJournalInTx(txApp core.App, tenant *access.AuthorizedTenant, journalID string, newDate DateOnly, memo string, newLines []subledgerJournalLine) error {
	entry, err := txApp.FindRecordById(CollectionJournalEntries, journalID)
	if err != nil {
		return fmt.Errorf("load journal %s to repost: %w", journalID, err)
	}
	if entry.GetString("company") != tenant.Company.Id {
		return ErrJournalNotFound
	}
	existing, err := loadJournalLines(txApp, tenant.Company.Id, entry.Id)
	if err != nil {
		return err
	}
	if err := ensureLinesNotReconciled(txApp, tenant.Company.Id, existing); err != nil {
		return err
	}
	oldDate, err := ParseDateOnly(entry.GetString("entry_date"))
	if err != nil {
		return err
	}
	if err := enforceCompanyLockDate(tenant.Company, oldDate); err != nil {
		return err
	}
	if err := enforceCompanyLockDate(tenant.Company, newDate); err != nil {
		return err
	}
	vlines, byPub, err := subledgerToValidated(newLines)
	if err != nil {
		return err
	}
	oldAccounts, err := loadExistingLineAccountsByRecordID(txApp, tenant.Company.Id, existing, false)
	if err != nil {
		return err
	}
	deltas, err := computeDeltaFromExistingAndNew(existing, vlines, byPub)
	if err != nil {
		return err
	}
	plan, err := preflightAccountBalances(mergeAccountMaps(oldAccounts, accountsByRecordID(byPub)), deltas)
	if err != nil {
		return err
	}
	entry.Set("entry_date", string(newDate))
	entry.Set("memo", memo)
	entry.Set("revision", entry.GetInt("revision")+1)
	if err := txApp.Save(entry); err != nil {
		return err
	}
	for _, old := range existing {
		if err := txApp.Delete(old); err != nil {
			return fmt.Errorf("delete replaced journal line: %w", err)
		}
	}
	createdLines, err := createJournalLinesFromInput(txApp, tenant.Company.Id, entry, newDate, true, vlines, byPub)
	if err != nil {
		return err
	}
	if err := stampSalesJournalFX(txApp, createdLines, newLines); err != nil {
		return err
	}
	return applyAccountBalances(txApp, plan)
}

func subledgerToValidated(lines []subledgerJournalLine) ([]validatedLine, map[int64]*core.Record, error) {
	out := make([]validatedLine, 0, len(lines))
	byPub := make(map[int64]*core.Record, len(lines))
	var debit, credit int64
	for i, ln := range lines {
		if ln.account == nil || (ln.debit > 0 && ln.credit > 0) || (ln.debit <= 0 && ln.credit <= 0) {
			return nil, nil, fmt.Errorf("%w: invalid journal line %d", ErrInvalidDocument, i+1)
		}
		pub := int64(ln.account.GetFloat("public_id"))
		byPub[pub] = ln.account
		out = append(out, validatedLine{
			accountPublicID:  pub,
			debit:            Cents(ln.debit),
			credit:           Cents(ln.credit),
			memo:             ln.memo,
			contactRecordID:  ln.contact,
			classRecordID:    ln.class,
			locationRecordID: ln.location,
			fundRecordID:     ln.fund,
		})
		debit += ln.debit
		credit += ln.credit
	}
	if debit != credit || debit == 0 {
		return nil, nil, fmt.Errorf("%w: sub-ledger journal unbalanced (debit=%d credit=%d)", ErrUnbalanced, debit, credit)
	}
	return out, byPub, nil
}

func formatCentsDecimal(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	return fmt.Sprintf("%s%d.%02d", sign, cents/100, cents%100)
}
