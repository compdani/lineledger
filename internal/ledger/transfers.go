package ledger

import (
	"context"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// transferAuthOptions is the machine scope for account transfers. Staff need
// the banking section; a key needs transfers:write, which banking:write also
// satisfies.
var transferAuthOptions = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{
		access.ActorStaff,
		access.ActorAPIKey,
		access.ActorIntegration,
		access.ActorWorker,
	},
	AllSections:    []auth.Section{auth.SectionBanking},
	RequiredScopes: []string{"transfers:write"},
}

const transferSourceKind = "transfer"

// TransferInput creates (ID==0) or updates a draft transfer. Amounts are
// denominated in the respective accounts' statement currencies.
type TransferInput struct {
	ID              int64  `json:"id"`
	FromAccountID   int64  `json:"from_account_id"`
	ToAccountID     int64  `json:"to_account_id"`
	TransferNo      string `json:"transfer_no"`
	TransferDate    string `json:"transfer_date"`
	FromAmountCents Cents  `json:"from_amount_cents"`
	ToAmountCents   Cents  `json:"to_amount_cents"`
	Memo            string `json:"memo"`
	IdempotencyKey  string `json:"idempotency_key,omitempty"`
}

// TransferResult is one transfer. Currency fields stay empty for home currency.
type TransferResult struct {
	ID               int64  `json:"id"`
	RecordID         string `json:"record_id,omitempty"`
	TransferNo       string `json:"transfer_no"`
	FromAccountID    int64  `json:"from_account_id"`
	ToAccountID      int64  `json:"to_account_id"`
	TransferDate     string `json:"transfer_date"`
	Memo             string `json:"memo"`
	FromAmountCents  Cents  `json:"from_amount_cents"`
	ToAmountCents    Cents  `json:"to_amount_cents"`
	HomeAmountCents  Cents  `json:"home_amount_cents,omitempty"`
	HasHomeAmount    bool   `json:"has_home_amount_cents,omitempty"`
	Status           string `json:"status"`
	JournalEntryID   int64  `json:"journal_entry_id,omitempty"`
	Updated          string `json:"updated"`
	FromCurrencyCode string `json:"-"`
	ToCurrencyCode   string `json:"-"`
	Replayed         bool   `json:"replayed,omitempty"`
}

// SaveTransfer creates or updates a draft transfer.
func (s *Service) SaveTransfer(ctx context.Context, actor *access.Principal, companyID string, input TransferInput) (TransferResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TransferResult{}, access.ErrInvalidActor
	}
	if _, err := ParseDateOnly(strings.TrimSpace(input.TransferDate)); err != nil {
		return TransferResult{}, fmt.Errorf("%w: invalid transfer_date", ErrInvalidDocument)
	}
	var out TransferResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, transferAuthOptions)
		if err != nil {
			return err
		}
		payload := input
		payload.IdempotencyKey = ""
		idemKey, reqHash, replayed, found, err := checkV1Idempotency[TransferResult](
			txApp, tenant, "transfer.save", input.IdempotencyKey, payload,
		)
		if err != nil {
			return err
		}
		if found {
			replayed.Replayed = true
			out = replayed
			return nil
		}
		rec, err := saveTransferInTx(txApp, tenant, input)
		if err != nil {
			return err
		}
		out, err = loadTransferResultInTx(txApp, rec)
		if err != nil {
			return err
		}
		if idemKey != "" {
			stored := out
			stored.Replayed = false
			if err := saveV1Idempotency(txApp, tenant, "transfer.save", idemKey, reqHash, stored); err != nil {
				return err
			}
		}
		return nil
	})
	if txErr != nil {
		return TransferResult{}, txErr
	}
	return out, nil
}

// GetTransfer returns one company transfer projection for the staff screen.
func (s *Service) GetTransfer(ctx context.Context, actor *access.Principal, companyID string, transferPublicID int64) (TransferResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TransferResult{}, access.ErrInvalidActor
	}
	var out TransferResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, transferAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionTransfers, tenant.Company.Id, transferPublicID)
		if err != nil || isRecordSoftDeleted(rec) {
			return ErrDocumentNotFound
		}
		out, err = loadTransferResultInTx(txApp, rec)
		return err
	})
	if err != nil {
		return TransferResult{}, err
	}
	return out, nil
}

// PostTransfer values each side in home cents and posts the spread to the
// exchange gain/loss account. Posted transfers have no repost path.
func (s *Service) PostTransfer(ctx context.Context, actor *access.Principal, companyID string, transferPublicID int64) (TransferResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TransferResult{}, access.ErrInvalidActor
	}
	var out TransferResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, transferAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionTransfers, tenant.Company.Id, transferPublicID)
		if err != nil {
			return err
		}
		out, err = postTransferInTx(ctx, txApp, tenant, rec)
		return err
	})
	if txErr != nil {
		return TransferResult{}, txErr
	}
	return out, nil
}

func postTransferInTx(ctx context.Context, txApp core.App, tenant *access.AuthorizedTenant, rec *core.Record) (TransferResult, error) {
	if rec.GetString("status") == "voided" {
		return TransferResult{}, fmt.Errorf("%w: a voided transfer cannot be posted", ErrDocumentConflict)
	}
	if rec.GetString("status") != "draft" || strings.TrimSpace(rec.GetString("journal_entry")) != "" {
		return TransferResult{}, fmt.Errorf("%w: transfer is already posted; void and recreate to change it", ErrDocumentConflict)
	}
	transferDate, err := ParseDateOnly(rec.GetString("transfer_date"))
	if err != nil {
		return TransferResult{}, fmt.Errorf("%w: invalid transfer_date", ErrInvalidDocument)
	}
	if err := enforceCompanyLockDate(tenant.Company, transferDate); err != nil {
		return TransferResult{}, err
	}
	fromAcc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("from_account"))
	if err != nil {
		return TransferResult{}, fmt.Errorf("%w: from_account missing", ErrInvalidDocument)
	}
	toAcc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("to_account"))
	if err != nil {
		return TransferResult{}, fmt.Errorf("%w: to_account missing", ErrInvalidDocument)
	}
	nowUTC := time.Now().UTC()
	memo := "Transfer " + rec.GetString("transfer_no")
	posting, err := buildTransferPosting(ctx, txApp, tenant.Company, rec, fromAcc, toAcc, transferDate, composeBankLineMemo(memo, rec.GetString("memo")))
	if err != nil {
		return TransferResult{}, err
	}
	jeRec, jePubID, _, _, err := postSubledgerJournalWithSourceInTx(
		txApp, tenant, transferDate, memo, transferSourceKind, rec.Id,
		rec.GetInt64("public_id"), true, posting, nowUTC,
	)
	if err != nil {
		return TransferResult{}, err
	}
	rec.Set("status", "posted")
	rec.Set("journal_entry", jeRec.Id)
	rec.Set("posted_at", nowUTC)
	rec.Set("has_home_amount_cents", true)
	if tenant.Principal.Kind == access.ActorStaff {
		rec.Set("posted_by_user", tenant.Principal.ActorID)
	}
	if err := txApp.Save(rec); err != nil {
		return TransferResult{}, err
	}
	if err := writeSubledgerJournalPosted(txApp, tenant, nowUTC, jeRec); err != nil {
		return TransferResult{}, err
	}
	if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "transfer.posted", "transfer", rec.Id, map[string]any{
		"transfer_no":  rec.GetString("transfer_no"),
		"journal_id":   jePubID,
		"amount_cents": rec.GetInt64("from_amount_cents"),
	}); err != nil {
		return TransferResult{}, err
	}
	return loadTransferResultInTx(txApp, rec)
}

// VoidTransfer reverses a posted transfer.
func (s *Service) VoidTransfer(ctx context.Context, actor *access.Principal, companyID string, transferPublicID int64) (TransferResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TransferResult{}, access.ErrInvalidActor
	}
	var out TransferResult
	txErr := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, transferAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionTransfers, tenant.Company.Id, transferPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") == "voided" {
			return fmt.Errorf("%w: transfer is already voided", ErrDocumentConflict)
		}
		if strings.TrimSpace(rec.GetString("journal_entry")) == "" || rec.GetString("status") != "posted" {
			return fmt.Errorf("%w: transfer is not posted", ErrDocumentConflict)
		}
		nowUTC := time.Now().UTC()
		if _, err := voidSubledgerJournalInTx(txApp, tenant, rec.GetString("journal_entry"), "Void of transfer "+rec.GetString("transfer_no"), nowUTC); err != nil {
			return err
		}
		rec.Set("status", "voided")
		stampDocumentVoid(rec, tenant, nowUTC)
		if err := txApp.Save(rec); err != nil {
			return err
		}
		if err := writeDocumentAuditRow(txApp, tenant, nowUTC, "transfer.voided", "transfer", rec.Id, map[string]any{
			"journal_entry_id": lookupRecordPublicID(txApp, CollectionJournalEntries, rec.GetString("journal_entry")),
			"transfer_no":      rec.GetString("transfer_no"),
		}); err != nil {
			return err
		}
		out, err = loadTransferResultInTx(txApp, rec)
		return err
	})
	if txErr != nil {
		return TransferResult{}, txErr
	}
	return out, nil
}

// DeleteDraftTransfer soft-deletes a transfer that has not been posted.
func (s *Service) DeleteDraftTransfer(ctx context.Context, actor *access.Principal, companyID string, transferPublicID int64) error {
	if s == nil || s.app == nil || s.authorizer == nil {
		return access.ErrInvalidActor
	}
	return s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, transferAuthOptions)
		if err != nil {
			return err
		}
		rec, err := findCompanyRecordByPublicID(txApp, CollectionTransfers, tenant.Company.Id, transferPublicID)
		if err != nil {
			return err
		}
		if rec.GetString("status") != "draft" || strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			return fmt.Errorf("%w: only a draft transfer can be deleted", ErrDocumentConflict)
		}
		rec.Set("deleted_at", time.Now().UTC())
		return txApp.Save(rec)
	})
}

func saveTransferInTx(txApp core.App, tenant *access.AuthorizedTenant, input TransferInput) (*core.Record, error) {
	if input.FromAccountID == input.ToAccountID {
		return nil, fmt.Errorf("%w: a transfer must move money between two different accounts", ErrInvalidDocument)
	}
	if input.FromAmountCents <= 0 || input.ToAmountCents <= 0 || int64(input.FromAmountCents) > MaxSafeCents || int64(input.ToAmountCents) > MaxSafeCents {
		return nil, fmt.Errorf("%w: transfer amounts must be greater than zero", ErrInvalidDocument)
	}
	fromAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.FromAccountID)
	if err != nil || fromAcc == nil || !isTransferAccount(fromAcc) {
		return nil, fmt.Errorf("%w: from_account %d cannot be used for a transfer", ErrInvalidDocument, input.FromAccountID)
	}
	toAcc, err := findCompanyAccount(txApp, tenant.Company.Id, input.ToAccountID)
	if err != nil || toAcc == nil || !isTransferAccount(toAcc) {
		return nil, fmt.Errorf("%w: to_account %d cannot be used for a transfer", ErrInvalidDocument, input.ToAccountID)
	}
	fromCurrency := effectiveAccountCurrency(tenant.Company, fromAcc)
	toCurrency := effectiveAccountCurrency(tenant.Company, toAcc)
	if err := validateTransferAmounts(fromCurrency, toCurrency, input.FromAmountCents, input.ToAmountCents); err != nil {
		return nil, err
	}
	for _, code := range []string{fromCurrency, toCurrency} {
		if err := validateTransferCurrency(txApp, tenant.Company, code); err != nil {
			return nil, err
		}
	}
	transferDate, err := ParseDateOnly(strings.TrimSpace(input.TransferDate))
	if err != nil {
		return nil, fmt.Errorf("%w: invalid transfer_date", ErrInvalidDocument)
	}
	var rec *core.Record
	number := strings.TrimSpace(input.TransferNo)
	if input.ID != 0 {
		rec, err = findCompanyRecordByPublicID(txApp, CollectionTransfers, tenant.Company.Id, input.ID)
		if err != nil {
			return nil, err
		}
		if rec.GetString("status") == "voided" {
			return nil, fmt.Errorf("%w: a voided transfer cannot be edited", ErrDocumentConflict)
		}
		if rec.GetString("status") != "draft" || strings.TrimSpace(rec.GetString("journal_entry")) != "" {
			return nil, fmt.Errorf("%w: this posted document cannot be edited; void and recreate", ErrDocumentConflict)
		}
		if number == "" {
			number = rec.GetString("transfer_no")
		}
	} else {
		col, err := txApp.FindCollectionByNameOrId(CollectionTransfers)
		if err != nil {
			return nil, err
		}
		pubID, err := NextSequence(txApp, "transfers.public_id")
		if err != nil {
			return nil, err
		}
		if number == "" {
			seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":transfer_no")
			if err != nil {
				return nil, err
			}
			number = fmt.Sprintf("XFR-%06d", seq)
		}
		rec = core.NewRecord(col)
		rec.Set("public_id", pubID)
		rec.Set("company", tenant.Company.Id)
		rec.Set("status", "draft")
		rec.Set("has_home_amount_cents", false)
		rec.Set("home_amount_cents", 0)
	}
	rec.Set("from_account", fromAcc.Id)
	rec.Set("to_account", toAcc.Id)
	rec.Set("transfer_no", number)
	rec.Set("transfer_date", string(transferDate))
	rec.Set("from_amount_cents", int64(input.FromAmountCents))
	rec.Set("to_amount_cents", int64(input.ToAmountCents))
	rec.Set("memo", strings.TrimSpace(input.Memo))
	rec.Set("from_currency_code", foreignTransferCode(tenant.Company, fromCurrency))
	rec.Set("to_currency_code", foreignTransferCode(tenant.Company, toCurrency))
	rec.Set("from_fx_rate", "")
	rec.Set("to_fx_rate", "")
	if err := txApp.Save(rec); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: transfer_no %q already exists", ErrDocumentConflict, number)
		}
		return nil, fmt.Errorf("save transfer: %w", err)
	}
	return rec, nil
}

func isTransferAccount(acc *core.Record) bool {
	if acc == nil {
		return false
	}
	subtype := acc.GetString("subtype")
	if subtype == "bank" || subtype == "credit_card" {
		return true
	}
	if acc.GetBool("use_in_transfers") && subtype != "accounts_receivable" && subtype != "accounts_payable" {
		return true
	}
	return false
}

func loadTransferResultInTx(txApp core.App, rec *core.Record) (TransferResult, error) {
	fromAcc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("from_account"))
	if err != nil {
		return TransferResult{}, err
	}
	toAcc, err := txApp.FindRecordById(CollectionAccounts, rec.GetString("to_account"))
	if err != nil {
		return TransferResult{}, err
	}
	result := TransferResult{
		ID: int64(rec.GetFloat("public_id")), TransferNo: rec.GetString("transfer_no"),
		FromAccountID: int64(fromAcc.GetFloat("public_id")), ToAccountID: int64(toAcc.GetFloat("public_id")),
		TransferDate: rec.GetString("transfer_date"), Memo: rec.GetString("memo"),
		FromCurrencyCode: rec.GetString("from_currency_code"), ToCurrencyCode: rec.GetString("to_currency_code"),
		FromAmountCents: Cents(rec.GetFloat("from_amount_cents")),
		ToAmountCents:   Cents(rec.GetFloat("to_amount_cents")),
		HasHomeAmount:   rec.GetBool("has_home_amount_cents"),
		Status:          rec.GetString("status"),
		Updated:         rec.GetString("updated"),
	}
	if result.HasHomeAmount {
		result.HomeAmountCents = Cents(rec.GetFloat("home_amount_cents"))
	}
	if je := rec.GetString("journal_entry"); je != "" {
		result.JournalEntryID = lookupRecordPublicID(txApp, CollectionJournalEntries, je)
	}
	return result, nil
}
