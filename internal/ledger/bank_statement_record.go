package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
)

const (
	// BankStatementImportSourceKind is the journal_entries.source_kind written on
	// direct journal entries posted from bank statement lines, mirroring
	// App\Models\BankStatementImport in AddStatementLineEntry.
	BankStatementImportSourceKind = "bank_statement_import"

	// BillPaymentSourceKind is the journal_entries.source_kind written on bill
	// payment journal entries posted from purchasing/AP or the bank statement
	// bill-payment branch, mirroring App\Models\BillPayment in BillPaymentPoster.
	BillPaymentSourceKind = "bill_payment"

	// BankStatementRecordBranchExpense and BankStatementRecordBranchBillPayment
	// name the dedicated RecordStatementLine posting branches outside the direct
	// journal entry branch.
	BankStatementRecordBranchExpense     = "expense"
	BankStatementRecordBranchBillPayment = "bill_payment"

	// Idempotency operation name scoped in ll_command_results.
	opBankStatementLineRecord = "bank_statement_line.record"

	// Audit resource and action written atomically alongside journal_entry.posted.
	auditResourceBankStatementLine       = "bank_statement_line"
	auditActionBankStatementLineRecorded = "bank_statement_line.recorded"

	// Fallback memo matching Laravel AddStatementLineEntry / RecordStatementLine.
	defaultBankStatementRecordMemo = "Bank statement import"

	// Reference rune cap matching Laravel RecordStatementLine::reference().
	bankStatementRecordReferenceMaxRunes = 100
)

var (
	// ErrBankStatementRecordUnsupportedBranch is returned when a statement line
	// recording request routes to the dedicated vendor/taxed expense or
	// bill-payment branch rather than the direct journal entry branch.
	ErrBankStatementRecordUnsupportedBranch = errors.New("bank statement line requires dedicated expense or bill-payment path")
)

// BankStatementRecordBranchError identifies the dedicated RecordStatementLine
// branch (expense or bill_payment) that owns a rejected recording request.
// It unwraps to both ErrBankStatementRecordUnsupportedBranch and
// ErrInvalidBankStatementImport.
type BankStatementRecordBranchError struct {
	Branch string
	Reason string
}

func (e *BankStatementRecordBranchError) Error() string {
	if e.Reason != "" {
		return fmt.Sprintf("bank statement line requires dedicated %s path: %s", e.Branch, e.Reason)
	}
	return fmt.Sprintf("bank statement line requires dedicated %s path", e.Branch)
}

func (e *BankStatementRecordBranchError) Unwrap() []error {
	return []error{ErrBankStatementRecordUnsupportedBranch, ErrInvalidBankStatementImport}
}

// BankStatementLineRecordInput records one reviewable bank statement line into
// the general ledger through Laravel RecordStatementLine's direct journal,
// bill-payment, or expense branch.
//
// Supported branches:
//   - outflow (amount_cents < 0) + payee + bill_id / bill_allocations ->
//     bill_payment (reusing SaveBillPayment / PostBillPayment transaction
//     primitives in home currency with live Banking authorization; foreign
//     bill payments remain separate).
//   - outflow (amount_cents < 0) + vendor/payee and/or purchase tax code(s)
//     without bill -> expense (explicit expenses + expense_lines persistence
//     and ExpensePoster posting in home or foreign currency with live Banking
//     authorization, signed exact-cent tax-inclusive allocation, recoverable
//     vs non-recoverable tax routing, stored FX rate locking + rounding plug,
//     filed-period lock guard, and vendor default learning).
//   - inflow (amount_cents > 0) with or without a contact -> direct journal
//     entry (contact is placed on the contra leg only, matching
//     AddStatementLineEntry).
//   - outflow (amount_cents < 0) with no contact, no tax codes, and no bill /
//     bill allocations -> direct journal entry.
//
// Staged vs committed review semantics (grounded in Laravel StatementImportCommitter,
// BankStatementLine::scopeForReview, and Juniper Tally bank_statement_commit.go):
//   - Staged imports (uploaded, parsing, needs_mapping, parsed, matching, ready,
//     failed) must not post journal entries directly before commit. Posting on a
//     staged import would break re-matching (bank_statement_match.go), conflict
//     with existing-match commit (bank_statement_commit.go), orphan entries if a
//     staged import is discarded, and bypass committed-import duplicate
//     fingerprint and one-to-one journal-line guards.
//   - Committed imports (status == "committed") preserve uncategorized unmatched
//     and suggested lines for the For Review queue; RecordBankStatementLine
//     records those lines directly into the ledger, leaving any completed
//     reconciliation untouched so the new uncleared bank line appears on the
//     account's next reconciliation.
type BankStatementLineRecordInput struct {
	StatementLineID       int64                         `json:"statement_line_id"`
	AccountID             int64                         `json:"account_id"`
	ContactID             *int64                        `json:"contact_id,omitempty"`
	BillID                *int64                        `json:"bill_id,omitempty"`
	BillAllocations       []BankStatementBillAllocation `json:"bill_allocations,omitempty"`
	TaxCodeID             *int64                        `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID    *int64                        `json:"secondary_tax_code_id,omitempty"`
	RememberVendorDefault *bool                         `json:"remember_vendor_default,omitempty"`
	ConfirmWarnings       bool                          `json:"confirm_warnings,omitempty"`
	IdempotencyKey        string                        `json:"idempotency_key,omitempty"`
}

// BankStatementLineRecordResult summarizes a recorded bank statement line and
// the balanced journal entry (and optional bill payment or expense) it posted.
type BankStatementLineRecordResult struct {
	Line                BankStatementLineResult `json:"line"`
	ImportID            int64                   `json:"bank_statement_import_id"`
	JournalEntryID      int64                   `json:"journal_entry_id"`
	JournalEntryNo      string                  `json:"journal_entry_no"`
	BankJournalLineID   int64                   `json:"bank_journal_line_id"`
	ContraJournalLineID int64                   `json:"contra_journal_line_id"`
	BillPaymentID       *int64                  `json:"bill_payment_id,omitempty"`
	BillPaymentNo       string                  `json:"bill_payment_no,omitempty"`
	ExpenseID           *int64                  `json:"expense_id,omitempty"`
	EntryDate           string                  `json:"entry_date"`
	AccountCurrency     string                  `json:"account_currency"`
	HomeCurrency        string                  `json:"home_currency"`
	AmountCents         Cents                   `json:"amount_cents"`
	HomeAmountCents     Cents                   `json:"home_amount_cents"`
	FXRate              string                  `json:"fx_rate,omitempty"`
	Replayed            bool                    `json:"replayed,omitempty"`
}

type bankStatementLineRecordReceipt struct {
	StatementLineID     int64                   `json:"statement_line_id"`
	ImportID            int64                   `json:"bank_statement_import_id"`
	JournalEntryID      int64                   `json:"journal_entry_id"`
	JournalEntryNo      string                  `json:"journal_entry_no"`
	BankJournalLineID   int64                   `json:"bank_journal_line_id"`
	ContraJournalLineID int64                   `json:"contra_journal_line_id"`
	BillPaymentID       *int64                  `json:"bill_payment_id,omitempty"`
	BillPaymentNo       string                  `json:"bill_payment_no,omitempty"`
	ExpenseID           *int64                  `json:"expense_id,omitempty"`
	EntryDate           string                  `json:"entry_date"`
	AccountCurrency     string                  `json:"account_currency"`
	HomeCurrency        string                  `json:"home_currency"`
	AmountCents         Cents                   `json:"amount_cents"`
	HomeAmountCents     Cents                   `json:"home_amount_cents"`
	FXRate              string                  `json:"fx_rate,omitempty"`
	LineSnapshot        BankStatementLineResult `json:"line_snapshot"`
}

// RecordBankStatementLine atomically posts one reviewable bank statement line
// from a committed statement import using the direct journal entry branch,
// the home-currency bill-payment branch, or the home/foreign-currency
// vendor/taxed expense branch of Laravel RecordStatementLine.
//
// Enforces live tenant and Banking write authorization (without broadening
// standalone AP/expense permissions), committed import state, reviewable line
// status (unmatched/suggested only, not already recorded, matched, duplicate, or
// ignored), stale/duplicate fingerprint protection, reconciled-line guard,
// bank/credit-card and category account eligibility (blocking self-category
// and AR/AP/Undeposited Funds control accounts), statement/account/category/bill
// currency parity, vendor/employee open-bill and stale-balance verification,
// exact full allocation for single and explicit multi-bill payments, explicit
// expense + expense_line persistence with signed exact-cent tax-inclusive
// allocation (primary and secondary, recoverable vs non-recoverable), filed
// tax period lock checks, vendor default learning, stored FX conversion with
// half-up rounding on direct postings, company lock_date / warn_date period
// safeguards, idempotency, and all-or-nothing ledger posting, balance cache
// updates, audit rows, and outbox.
func (s *Service) RecordBankStatementLine(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	input BankStatementLineRecordInput,
) (BankStatementLineRecordResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementLineRecordResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return BankStatementLineRecordResult{}, err
		}
	}
	if input.StatementLineID <= 0 || input.StatementLineID > MaxSafeCents {
		return BankStatementLineRecordResult{}, ErrBankStatementLineNotFound
	}
	if err := validateOptionalIdempotencyKey(input.IdempotencyKey); err != nil {
		return BankStatementLineRecordResult{}, err
	}
	if err := validateRecordStatementLineInputShape(input); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	canonicalPayload := struct {
		StatementLineID       int64                         `json:"statement_line_id"`
		AccountID             int64                         `json:"account_id"`
		ContactID             *int64                        `json:"contact_id,omitempty"`
		BillID                *int64                        `json:"bill_id,omitempty"`
		BillAllocations       []BankStatementBillAllocation `json:"bill_allocations,omitempty"`
		TaxCodeID             *int64                        `json:"tax_code_id,omitempty"`
		SecondaryTaxCodeID    *int64                        `json:"secondary_tax_code_id,omitempty"`
		RememberVendorDefault *bool                         `json:"remember_vendor_default,omitempty"`
		ConfirmWarnings       bool                          `json:"confirm_warnings,omitempty"`
	}{
		StatementLineID:       input.StatementLineID,
		AccountID:             input.AccountID,
		ContactID:             input.ContactID,
		BillID:                input.BillID,
		BillAllocations:       input.BillAllocations,
		TaxCodeID:             input.TaxCodeID,
		SecondaryTaxCodeID:    input.SecondaryTaxCodeID,
		RememberVendorDefault: input.RememberVendorDefault,
		ConfirmWarnings:       input.ConfirmWarnings,
	}

	var out BankStatementLineRecordResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, authErr := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if authErr != nil {
			return authErr
		}

		idemKey, reqHash, receipt, found, idemErr := checkV1Idempotency[bankStatementLineRecordReceipt](
			txApp, tenant, opBankStatementLineRecord, input.IdempotencyKey, canonicalPayload,
		)
		if idemErr != nil {
			return idemErr
		}
		if found {
			replayed, replayErr := replayBankStatementLineRecordInTx(txApp, tenant.Company.Id, receipt)
			if replayErr != nil {
				return replayErr
			}
			out = replayed
			return nil
		}

		res, recErr := recordBankStatementLineInTx(ctx, txApp, tenant, input, time.Now().UTC())
		if recErr != nil {
			return recErr
		}

		if idemKey != "" {
			var receiptBillPayID *int64
			if res.BillPaymentID != nil {
				v := *res.BillPaymentID
				receiptBillPayID = &v
			}
			var receiptExpenseID *int64
			if res.ExpenseID != nil {
				v := *res.ExpenseID
				receiptExpenseID = &v
			}
			if err := saveV1Idempotency(txApp, tenant, opBankStatementLineRecord, idemKey, reqHash, bankStatementLineRecordReceipt{
				StatementLineID:     res.Line.ID,
				ImportID:            res.ImportID,
				JournalEntryID:      res.JournalEntryID,
				JournalEntryNo:      res.JournalEntryNo,
				BankJournalLineID:   res.BankJournalLineID,
				ContraJournalLineID: res.ContraJournalLineID,
				BillPaymentID:       receiptBillPayID,
				BillPaymentNo:       res.BillPaymentNo,
				ExpenseID:           receiptExpenseID,
				EntryDate:           res.EntryDate,
				AccountCurrency:     res.AccountCurrency,
				HomeCurrency:        res.HomeCurrency,
				AmountCents:         res.AmountCents,
				HomeAmountCents:     res.HomeAmountCents,
				FXRate:              res.FXRate,
				LineSnapshot:        res.Line,
			}); err != nil {
				return err
			}
		}

		out = res
		return nil
	})
	return out, err
}

func validateRecordStatementLineInputShape(input BankStatementLineRecordInput) error {
	if input.AccountID < 0 || input.AccountID > MaxSafeCents {
		return fmt.Errorf("%w: account_id is invalid", ErrInvalidBankStatementImport)
	}
	if input.ContactID != nil && (*input.ContactID <= 0 || *input.ContactID > MaxSafeCents) {
		return fmt.Errorf("%w: contact_id is invalid", ErrInvalidBankStatementImport)
	}
	if input.BillID != nil && (*input.BillID <= 0 || *input.BillID > MaxSafeCents) {
		return fmt.Errorf("%w: bill_id is invalid", ErrInvalidBankStatementImport)
	}
	if input.TaxCodeID != nil && (*input.TaxCodeID <= 0 || *input.TaxCodeID > MaxSafeCents) {
		return fmt.Errorf("%w: tax_code_id is invalid", ErrInvalidBankStatementImport)
	}
	if input.SecondaryTaxCodeID != nil && (*input.SecondaryTaxCodeID <= 0 || *input.SecondaryTaxCodeID > MaxSafeCents) {
		return fmt.Errorf("%w: secondary_tax_code_id is invalid", ErrInvalidBankStatementImport)
	}
	if len(input.BillAllocations) > v1BankingMaxLines {
		return fmt.Errorf("%w: bill_allocations exceeds maximum size of %d", ErrInvalidBankStatementImport, v1BankingMaxLines)
	}
	if len(input.BillAllocations) > 0 {
		seenBills := make(map[int64]struct{}, len(input.BillAllocations))
		for i, alloc := range input.BillAllocations {
			if alloc.BillID <= 0 || alloc.BillID > MaxSafeCents {
				return fmt.Errorf("%w: bill_allocations[%d].bill_id is invalid", ErrInvalidBankStatementImport, i)
			}
			if alloc.AmountCents <= 0 || int64(alloc.AmountCents) > MaxSafeCents {
				return fmt.Errorf("%w: bill_allocations[%d].amount_cents must be positive", ErrInvalidBankStatementImport, i)
			}
			if _, dup := seenBills[alloc.BillID]; dup {
				return fmt.Errorf("%w: duplicate bill_id %d in bill_allocations", ErrInvalidBankStatementImport, alloc.BillID)
			}
			seenBills[alloc.BillID] = struct{}{}
		}
	}
	return nil
}

// recordBankStatementLineInTx validates and posts one reviewable bank statement
// line through either the bill-payment branch or the direct journal branch
// inside an active write transaction. All bill-payment, bill, ledger,
// statement-line, import-counter, audit, and outbox mutations share txApp so
// any error rolls back completely.
func recordBankStatementLineInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	input BankStatementLineRecordInput,
	nowUTC time.Time,
) (BankStatementLineRecordResult, error) {
	company := tenant.Company

	lineRec, err := findBankStatementLineByPublicID(txApp, company.Id, input.StatementLineID)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	linePubID, err := int64FromRecord(lineRec, "public_id")
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	impRecID := strings.TrimSpace(lineRec.GetString("bank_statement_import"))
	impRec, err := txApp.FindRecordById(CollectionBankStatementImports, impRecID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement import for line %d no longer exists", ErrBankStatementImportConflict, linePubID)
		}
		return BankStatementLineRecordResult{}, fmt.Errorf("load bank statement import %s: %w", impRecID, err)
	}
	if impRec.GetString("company") != company.Id {
		return BankStatementLineRecordResult{}, ErrBankStatementLineNotFound
	}
	importPubID, err := int64FromRecord(impRec, "public_id")
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	// Grounded staged vs committed review semantics: standalone recording runs
	// only on committed imports whose uncategorized lines were handed off to the
	// For Review queue. Staged (uploaded/parsing/needs_mapping/parsed/matching/
	// ready/failed) imports remain zero-posting until commit.
	importStatus := strings.TrimSpace(impRec.GetString("status"))
	if importStatus != BankStatementImportStatusCommitted {
		return BankStatementLineRecordResult{}, fmt.Errorf(
			"%w: statement import %d in status %q must be committed before recording a line directly",
			ErrBankStatementImportConflict,
			importPubID,
			importStatus,
		)
	}

	// Already-recorded / status / reconciled / stale-link guards.
	if strings.TrimSpace(lineRec.GetString("created_journal_entry")) != "" {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d has already been added to the books", ErrBankStatementImportConflict, linePubID)
	}

	prevStatus := strings.TrimSpace(lineRec.GetString("match_status"))
	existingMatchedJL := strings.TrimSpace(lineRec.GetString("matched_journal_line"))
	switch prevStatus {
	case StatementLineMatchStatusUnmatched:
		// An unmatched line carrying a lingering matched_journal_line is stale;
		// verify whether it points to a reconciled/cleared or active line and refuse.
		if existingMatchedJL != "" {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: unmatched statement line %d has a stale matched journal line link", ErrBankStatementImportConflict, linePubID)
		}
	case StatementLineMatchStatusSuggested:
		// Suggested lines carry an unconfirmed candidate match; recording replaces
		// that suggestion with a new posted entry without touching the candidate.
	case StatementLineMatchStatusCreated:
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d has already been marked as created", ErrBankStatementImportConflict, linePubID)
	case StatementLineMatchStatusMatched:
		if existingMatchedJL != "" {
			if reconciled, checkErr := isJournalLineClearedOrReconciledInTx(txApp, company.Id, existingMatchedJL); checkErr != nil {
				return BankStatementLineRecordResult{}, checkErr
			} else if reconciled {
				return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d is matched to a cleared or reconciled journal line", ErrBankStatementImportConflict, linePubID)
			}
		}
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d is already matched to an existing journal line", ErrBankStatementImportConflict, linePubID)
	case StatementLineMatchStatusDuplicate:
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d is marked as a duplicate and cannot be recorded", ErrBankStatementImportConflict, linePubID)
	case StatementLineMatchStatusIgnored:
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d is ignored and cannot be recorded", ErrBankStatementImportConflict, linePubID)
	default:
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d has unsupported match_status %q", ErrInvalidBankStatementImport, linePubID, prevStatus)
	}

	// Bank/credit-card account ownership, eligibility, and statement currency check.
	bankAccRecID := strings.TrimSpace(impRec.GetString("account"))
	if strings.TrimSpace(lineRec.GetString("account")) != bankAccRecID {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d account does not match import %d", ErrBankStatementImportConflict, linePubID, importPubID)
	}
	bankAcc, err := txApp.FindRecordById(CollectionAccounts, bankAccRecID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement bank account is no longer available", ErrBankStatementImportConflict)
		}
		return BankStatementLineRecordResult{}, fmt.Errorf("load statement bank account %s: %w", bankAccRecID, err)
	}
	if err := validateAccountEligibility(bankAcc, company.Id, true); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement bank account is unavailable: %v", ErrBankStatementImportConflict, err)
	}
	bankSubtype := strings.TrimSpace(bankAcc.GetString("subtype"))
	if bankSubtype != "bank" && bankSubtype != "credit_card" {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: account subtype %q is not bank or credit_card", ErrInvalidBankStatementImport, bankSubtype)
	}
	bankAccPubID, err := int64FromRecord(bankAcc, "public_id")
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	// Duplicate fingerprint guard: refuse if another active matched/created line
	// on this import or another committed import for the same bank account already
	// claimed this fingerprint. Duplicate/ignored sibling rows do not block the
	// original reviewable line.
	if fp := strings.TrimSpace(lineRec.GetString("fingerprint")); fp != "" {
		if dupErr := ensureFingerprintNotAlreadyPostedOrMatchedInTx(txApp, company.Id, bankAcc.Id, lineRec.Id, linePubID, fp); dupErr != nil {
			return BankStatementLineRecordResult{}, dupErr
		}
	}

	// Statement line amount & date validation.
	amountCents, err := CentsFromRecord(lineRec.GetFloat("amount_cents"))
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	if amountCents == 0 {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement line %d amount_cents must be non-zero", ErrInvalidBankStatementImport, linePubID)
	}
	isOutflow := amountCents < 0
	absForeign := amountCents
	if absForeign < 0 {
		absForeign = -absForeign
	}

	txnDate, err := ParseDateOnly(strings.TrimSpace(lineRec.GetString("txn_date")))
	if err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: invalid statement line %d txn_date %q", ErrInvalidBankStatementImport, linePubID, lineRec.GetString("txn_date"))
	}

	// Category check first (matching RecordStatementLine::handle + StatementLineCategoryGuard).
	var categoryAcc *core.Record
	if input.AccountID > 0 {
		if input.AccountID == bankAccPubID {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: choose a category other than the bank account itself", ErrInvalidBankStatementImport)
		}
		catAcc, catErr := resolveRecordStatementCategoryAccountInTx(txApp, company.Id, input.AccountID)
		if catErr != nil {
			return BankStatementLineRecordResult{}, catErr
		}
		categoryAcc = catAcc
	}

	// Contact resolution (matching RecordStatementLine::resolveContact).
	var contactRec *core.Record
	if input.ContactID != nil {
		cRec, cErr := resolveRecordStatementContactInTx(txApp, company.Id, *input.ContactID)
		if cErr != nil {
			return BankStatementLineRecordResult{}, cErr
		}
		contactRec = cRec
	}

	// Currency parity: statement currency must match bank account currency across
	// every posting branch (direct journal and bill payment).
	homeCurrency := strings.ToUpper(strings.TrimSpace(company.GetString("currency_code")))
	if homeCurrency == "" {
		homeCurrency = "USD"
	}
	bankRawCurrency := strings.ToUpper(strings.TrimSpace(bankAcc.GetString("currency_code")))
	isForeign := bankRawCurrency != "" && bankRawCurrency != homeCurrency
	accountCurrency := homeCurrency
	if isForeign {
		accountCurrency = bankRawCurrency
	}

	var meta BankStatementImportParseMeta
	if rawMeta := strings.TrimSpace(impRec.GetString("parse_meta")); rawMeta != "" && rawMeta != "null" {
		if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: invalid staged statement metadata", ErrBankStatementImportConflict)
		}
	}
	if stmtCurrency := strings.ToUpper(strings.TrimSpace(meta.Currency)); stmtCurrency != "" && stmtCurrency != accountCurrency {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: statement currency %s does not match account currency %s", ErrInvalidBankStatementImport, stmtCurrency, accountCurrency)
	}

	// Branch routing checks:
	//   - outflow + payee + bill_id / bill_allocations -> bill_payment
	//   - outflow + tax_code / vendor (without bill) -> expense (preserved separately)
	//   - otherwise -> direct journal entry
	paysBills := input.BillID != nil || len(input.BillAllocations) > 0
	if paysBills {
		if contactRec == nil {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: choose the vendor before paying one of their bills", ErrInvalidBankStatementImport)
		}
		if !isOutflow {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: a bill can only be paid by money going out", ErrInvalidBankStatementImport)
		}
		return recordBankStatementLineBillPaymentInTx(
			ctx,
			txApp,
			tenant,
			lineRec,
			linePubID,
			impRec,
			importPubID,
			bankAcc,
			bankAccPubID,
			categoryAcc,
			contactRec,
			prevStatus,
			amountCents,
			absForeign,
			txnDate,
			homeCurrency,
			accountCurrency,
			isForeign,
			input,
			nowUTC,
		)
	}

	hasTax := input.TaxCodeID != nil || input.SecondaryTaxCodeID != nil
	if hasTax {
		if input.TaxCodeID != nil && input.SecondaryTaxCodeID != nil && *input.TaxCodeID == *input.SecondaryTaxCodeID {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: choose two different tax codes", ErrInvalidBankStatementImport)
		}
		if !isOutflow {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: purchase tax codes only apply to outflows", ErrInvalidBankStatementImport)
		}
	}

	if isOutflow && (contactRec != nil || hasTax) {
		return recordBankStatementLineExpenseInTx(
			ctx,
			txApp,
			tenant,
			lineRec,
			linePubID,
			impRec,
			importPubID,
			bankAcc,
			bankAccPubID,
			categoryAcc,
			contactRec,
			prevStatus,
			amountCents,
			absForeign,
			txnDate,
			homeCurrency,
			accountCurrency,
			isForeign,
			input,
			nowUTC,
		)
	}

	// Direct journal branch requires a usable category account.
	if categoryAcc == nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: choose a category for this transaction", ErrInvalidBankStatementImport)
	}

	catRawCurrency := strings.ToUpper(strings.TrimSpace(categoryAcc.GetString("currency_code")))
	if catRawCurrency != "" && catRawCurrency != homeCurrency && catRawCurrency != accountCurrency {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: that category is an account in another currency — record a transfer between the two accounts instead", ErrInvalidBankStatementImport)
	}

	// Period lock_date / warn_date check (matching JournalPoster + service.go).
	warnCheck, periodErr := checkPeriodDates(company, []DateOnly{txnDate}, input.ConfirmWarnings)
	if periodErr != nil {
		return BankStatementLineRecordResult{}, periodErr
	}

	// Foreign-currency conversion using stored rates (no network calls) and
	// half-away-from-zero rounding (matching Laravel Currency::toHomeCents).
	homeCents := absForeign
	var fxCurrency, fxRate string
	var foreignCents Cents
	if isForeign {
		rawRate, rateErr := LookupExchangeRate(txApp, company.Id, accountCurrency, homeCurrency, txnDate)
		if rateErr != nil {
			return BankStatementLineRecordResult{}, rateErr
		}
		normalizedRate, ok := NormalizeFXRate(rawRate)
		if !ok {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: invalid exchange rate %q for %s->%s", ErrInvalidExchangeRate, rawRate, accountCurrency, homeCurrency)
		}
		converted, mulErr := absForeign.MultiplyDecimal(normalizedRate, RoundHalfAwayFromZero)
		if mulErr != nil {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: %v", ErrAmountRange, mulErr)
		}
		if converted <= 0 {
			return BankStatementLineRecordResult{}, fmt.Errorf("%w: converted home amount must be positive", ErrInvalidBankStatementImport)
		}
		homeCents = converted
		fxCurrency = accountCurrency
		fxRate = normalizedRate
		foreignCents = absForeign
	}

	// Build balanced two-leg journal entry (AddStatementLineEntry parity).
	rawDesc := lineRec.GetString("description")
	entryMemo := rawDesc
	lineMemo := rawDesc
	if strings.TrimSpace(rawDesc) == "" {
		entryMemo = defaultBankStatementRecordMemo
		lineMemo = ""
	}
	contactRecID := ""
	if contactRec != nil {
		contactRecID = contactRec.Id
	}

	type recordLegSpec struct {
		acc           *core.Record
		debit         Cents
		credit        Cents
		foreignDebit  Cents
		foreignCredit Cents
		contactRecID  string
		isBankLine    bool
	}

	var specs [2]recordLegSpec
	if amountCents > 0 {
		// Money in: DR bank account, CR category/contra account (with optional contact on contra leg).
		specs = [2]recordLegSpec{
			{
				acc:          bankAcc,
				debit:        homeCents,
				foreignDebit: foreignCents,
				isBankLine:   true,
			},
			{
				acc:           categoryAcc,
				credit:        homeCents,
				foreignCredit: foreignCents,
				contactRecID:  contactRecID,
			},
		}
	} else {
		// Money out: DR category/contra account, CR bank account.
		specs = [2]recordLegSpec{
			{
				acc:          categoryAcc,
				debit:        homeCents,
				foreignDebit: foreignCents,
			},
			{
				acc:           bankAcc,
				credit:        homeCents,
				foreignCredit: foreignCents,
				isBankLine:    true,
			},
		}
	}

	// Preflight balance cache updates on fresh account records before writing.
	deltas := make(map[string]*rawAccountDelta, 2)
	accountsByID := make(map[string]*core.Record, 2)
	for _, sp := range specs {
		freshAcc, accErr := txApp.FindRecordById(CollectionAccounts, sp.acc.Id)
		if accErr != nil {
			return BankStatementLineRecordResult{}, fmt.Errorf("reload account %s: %w", sp.acc.Id, accErr)
		}
		accountsByID[freshAcc.Id] = freshAcc
		addDelta(deltas, freshAcc.Id, sp.debit, sp.credit)
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	entryNo, err := nextJournalEntryNo(txApp, company.Id)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	entryPubID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	linesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalLines)
	if err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("load %s collection: %w", CollectionJournalLines, err)
	}

	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPubID)
	entry.Set("company", company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(txnDate))
	entry.Set("memo", entryMemo)
	entry.Set("source_kind", BankStatementImportSourceKind)
	entry.Set("source_public_id", importPubID)
	entry.Set("has_source_public_id", true)
	entry.Set("revision", int64(1))
	if err := saveObservedDraft(txApp, tenant, entry, "journal_entry"); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("save bank statement journal entry: %w", err)
	}

	createdLines := make([]*core.Record, 0, 2)
	var (
		bankLineRec      *core.Record
		bankLinePubID    int64
		contraLinePubID  int64
		hasContactColumn = linesCol.Fields.GetByName("contact") != nil
	)
	for i, sp := range specs {
		lineID, seqErr := NextSequence(txApp, SequenceScopePublicJournalLines)
		if seqErr != nil {
			return BankStatementLineRecordResult{}, seqErr
		}
		jl := core.NewRecord(linesCol)
		jl.Set("public_id", lineID)
		jl.Set("company", company.Id)
		jl.Set("journal_entry", entry.Id)
		jl.Set("account", sp.acc.Id)
		jl.Set("debit_cents", int64(sp.debit))
		jl.Set("credit_cents", int64(sp.credit))
		jl.Set("memo", lineMemo)
		jl.Set("line_order", i)
		jl.Set("entry_date", string(txnDate))
		if sp.contactRecID != "" && hasContactColumn {
			jl.Set("contact", sp.contactRecID)
		}
		if fxCurrency != "" {
			jl.Set("currency_code", fxCurrency)
			jl.Set("fx_rate", fxRate)
			jl.Set("foreign_debit_cents", int64(sp.foreignDebit))
			jl.Set("foreign_credit_cents", int64(sp.foreignCredit))
		}
		if err := saveObservedDraft(txApp, tenant, jl, "journal_line"); err != nil {
			return BankStatementLineRecordResult{}, fmt.Errorf("save bank statement journal line %d: %w", i, err)
		}
		createdLines = append(createdLines, jl)
		if sp.isBankLine {
			bankLineRec = jl
			bankLinePubID = lineID
		} else {
			contraLinePubID = lineID
		}
	}

	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		entry.Set("posted_by_user", staffID)
	}
	if err := txApp.Save(entry); err != nil {
		return BankStatementLineRecordResult{}, err
	}
	for _, line := range createdLines {
		line.Set("is_posted", true)
		if err := txApp.Save(line); err != nil {
			return BankStatementLineRecordResult{}, err
		}
	}

	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	// Stamp bank_statement_lines record (matching RecordStatementLine.php lines 130-141).
	lineRec.Set("suggested_account", categoryAcc.Id)
	lineRec.Set("suggested_contact", contactRecID)
	lineRec.Set("suggested_bill", "")
	lineRec.Set("suggested_bill_allocations", nil)
	lineRec.Set("suggested_tax_code", "")
	lineRec.Set("suggested_secondary_tax_code", "")
	if strings.TrimSpace(lineRec.GetString("suggestion_source")) == "" {
		lineRec.Set("suggestion_source", StatementSuggestionSourceUser)
	}
	lineRec.Set("created_journal_entry", entry.Id)
	lineRec.Set("matched_journal_line", bankLineRec.Id)
	lineRec.Set("match_status", StatementLineMatchStatusCreated)
	lineRec.Set("has_match_confidence", false)
	lineRec.Set("match_confidence", 0)
	if prevStatus == StatementLineMatchStatusSuggested {
		lineRec.Set("match_reason", "")
	}
	if err := txApp.Save(lineRec); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("update recorded bank statement line %d: %w", linePubID, err)
	}

	// Keep parent bank_statement_imports.created_count synchronized with live created lines.
	createdCount, err := countCreatedLinesOnImportInTx(txApp, company.Id, impRec.Id)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	impRec.Set("created_count", createdCount)
	if err := txApp.Save(impRec); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("update bank statement import %d created_count: %w", importPubID, err)
	}

	// Atomic journal posting audit + outbox + statement-line audit rows.
	postSnap := snapshotV1JournalEntry(entry, createdLines, accountsByID)
	attachWarningAudit(postSnap, warnCheck)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, postSnap); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	outboxRes := Result{
		EntryID:  entryPubID,
		EntryNo:  entryNo,
		Revision: 1,
		Posted:   true,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r1", auditActionPosted, company.Id, entryPubID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, entry, outboxRes, txnDate); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	catPubID, _ := int64FromRecord(categoryAcc, "public_id")
	recordAuditPayload := map[string]any{
		"public_id":                linePubID,
		"bank_statement_import_id": importPubID,
		"bank_account_id":          bankAccPubID,
		"category_account_id":      catPubID,
		"previous_match_status":    prevStatus,
		"journal_entry_id":         entryPubID,
		"journal_entry_no":         entryNo,
		"bank_journal_line_id":     bankLinePubID,
		"contra_journal_line_id":   contraLinePubID,
		"entry_date":               string(txnDate),
		"amount_cents":             int64(amountCents),
		"home_amount_cents":        int64(homeCents),
		"account_currency":         accountCurrency,
		"home_currency":            homeCurrency,
	}
	if contactRec != nil {
		if contactPubID, cErr := int64FromRecord(contactRec, "public_id"); cErr == nil {
			recordAuditPayload["contact_id"] = contactPubID
		}
	}
	if fxRate != "" {
		recordAuditPayload["fx_rate"] = fxRate
	}
	attachWarningAudit(recordAuditPayload, warnCheck)
	if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementLine, auditActionBankStatementLineRecorded, lineRec.Id, recordAuditPayload); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	lineRes, err := buildBankStatementLineResult(txApp, company.Id, importPubID, bankAccPubID, lineRec)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	return BankStatementLineRecordResult{
		Line:                lineRes,
		ImportID:            importPubID,
		JournalEntryID:      entryPubID,
		JournalEntryNo:      entryNo,
		BankJournalLineID:   bankLinePubID,
		ContraJournalLineID: contraLinePubID,
		EntryDate:           string(txnDate),
		AccountCurrency:     accountCurrency,
		HomeCurrency:        homeCurrency,
		AmountCents:         amountCents,
		HomeAmountCents:     homeCents,
		FXRate:              fxRate,
	}, nil
}

// recordBankStatementLineBillPaymentInTx executes Laravel RecordStatementLine's
// bill-payment branch inside the caller's Banking-authorized transaction.
//
// Reuses purchasing/AP saveBillPaymentInTx and postBillPaymentInTx primitives
// directly on txApp without broadening standalone AP permissions. Enforces:
//   - same company/account currency (foreign-currency bills are not supported
//     until AP multi-currency schema and FX gain/loss posting exist);
//   - explicit BillAllocations taking precedence over single BillID;
//   - vendor/employee contact role and bill_type compatibility (no mixing
//     vendor bills and employee reimbursements);
//   - open bill status and live remaining open balance (stale balance guard);
//   - exact full allocation of the statement outflow amount (single bill paid
//     in full; explicit allocations summing exactly to abs(amount_cents));
//   - required control account (Accounts Payable or Employee Reimbursements
//     Payable) and period lock_date / warn_date safeguards;
//   - correct source association (journal_entries.source_kind = "bill_payment",
//     source_public_id = bill_payment.public_id, bank_statement_lines linked to
//     created_journal_entry and bank-side matched_journal_line, tax cleared).
func recordBankStatementLineBillPaymentInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	lineRec *core.Record,
	linePubID int64,
	impRec *core.Record,
	importPubID int64,
	bankAcc *core.Record,
	bankAccPubID int64,
	categoryAcc *core.Record,
	contactRec *core.Record,
	prevStatus string,
	amountCents Cents,
	absAmount Cents,
	txnDate DateOnly,
	homeCurrency string,
	accountCurrency string,
	isForeign bool,
	input BankStatementLineRecordInput,
	nowUTC time.Time,
) (BankStatementLineRecordResult, error) {
	company := tenant.Company

	paymentCurrency := ""
	if isForeign {
		paymentCurrency = accountCurrency
	}

	contactPubID, err := int64FromRecord(contactRec, "public_id")
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	validateBillSettleable := func(billPubID int64) (*core.Record, string, int64, error) {
		billRec, findErr := findCompanyRecordByPublicID(txApp, CollectionBills, company.Id, billPubID)
		if findErr != nil || isRecordSoftDeleted(billRec) {
			return nil, "", 0, fmt.Errorf("%w: bill %d no longer exists", ErrInvalidBankStatementImport, billPubID)
		}
		if billRec.GetString("contact") != contactRec.Id {
			return nil, "", 0, fmt.Errorf("%w: bill %d belongs to a different payee", ErrInvalidBankStatementImport, billPubID)
		}
		billType := normalizedBillType(billRec.GetString("bill_type"))
		switch billType {
		case "vendor":
			if !contactRec.GetBool("is_vendor") {
				return nil, "", 0, fmt.Errorf("%w: contact %d is not a vendor — check the contact's roles", ErrInvalidBankStatementImport, contactPubID)
			}
		case "employee_reimbursement":
			if !contactRec.GetBool("is_employee") {
				return nil, "", 0, fmt.Errorf("%w: only an employee can be paid a reimbursement — check the contact's roles", ErrInvalidBankStatementImport)
			}
			if isForeign {
				return nil, "", 0, fmt.Errorf("%w: reimbursements are paid in your home currency (%s) — choose a home-currency bank account", ErrInvalidBankStatementImport, homeCurrency)
			}
		default:
			return nil, "", 0, fmt.Errorf("%w: unsupported bill_type %q on bill %d", ErrInvalidBankStatementImport, billType, billPubID)
		}

		// Exact currency parity matching Laravel OpenBillMatcher::currencyCompatible:
		// the bill and statement bank account must be denominated in the same currency.
		billCurrency := effectiveBillCurrency(company, billRec)
		if billCurrency != accountCurrency {
			return nil, "", 0, fmt.Errorf("%w: the bill (%s) and the bank account (%s) use different currencies — pay it from the Bills screen", ErrInvalidBankStatementImport, billCurrency, accountCurrency)
		}
		if isForeign {
			if _, fxErr := validateForeignBillForPayment(txApp, company, billRec, accountCurrency); fxErr != nil {
				return nil, "", 0, mapBillPaymentRecordError(fxErr)
			}
		} else {
			if homeErr := ensureBillIsHomeCurrencyForPayment(txApp, company, billRec); homeErr != nil {
				return nil, "", 0, mapBillPaymentRecordError(homeErr)
			}
		}

		billNo := strings.TrimSpace(billRec.GetString("bill_no"))
		if billNo == "" {
			billNo = fmt.Sprintf("#%d", billPubID)
		}
		status := strings.TrimSpace(billRec.GetString("status"))
		if status != "posted" && status != "partial" {
			return nil, "", 0, fmt.Errorf("%w: bill %s in status %q is no longer open", ErrBankStatementImportConflict, billNo, status)
		}
		openCents, _, openErr := billOpenBalanceCentsInTx(txApp, company.Id, billRec)
		if openErr != nil {
			return nil, "", 0, openErr
		}
		if openCents <= 0 {
			return nil, "", 0, fmt.Errorf("%w: bill %s has no remaining balance", ErrBankStatementImportConflict, billNo)
		}
		return billRec, billType, openCents, nil
	}

	var (
		explicitAllocations = len(input.BillAllocations) > 0
		singleBillRec       *core.Record
		normalizedAllocs    []BankStatementBillAllocation
		applications        []BillPaymentApplicationInput
		paymentType         string
	)

	if explicitAllocations {
		normalizedAllocs = make([]BankStatementBillAllocation, 0, len(input.BillAllocations))
		applications = make([]BillPaymentApplicationInput, 0, len(input.BillAllocations))
		var allocSum Cents
		for _, alloc := range input.BillAllocations {
			billRec, billType, openCents, vErr := validateBillSettleable(alloc.BillID)
			if vErr != nil {
				return BankStatementLineRecordResult{}, vErr
			}
			if paymentType != "" && billType != paymentType {
				return BankStatementLineRecordResult{}, fmt.Errorf("%w: bills and reimbursements cannot be paid together — record them as separate lines", ErrInvalidBankStatementImport)
			}
			paymentType = billType
			if int64(alloc.AmountCents) > openCents {
				billNo := strings.TrimSpace(billRec.GetString("bill_no"))
				if billNo == "" {
					billNo = fmt.Sprintf("#%d", alloc.BillID)
				}
				return BankStatementLineRecordResult{}, fmt.Errorf(
					"%w: bill %s remaining balance (%d) changed since it was offered — allocation %d exceeds open balance",
					ErrBankStatementImportConflict,
					billNo,
					openCents,
					int64(alloc.AmountCents),
				)
			}
			var addErr error
			allocSum, addErr = allocSum.Add(alloc.AmountCents)
			if addErr != nil {
				return BankStatementLineRecordResult{}, fmt.Errorf("%w: %v", ErrAmountRange, addErr)
			}
			normalizedAllocs = append(normalizedAllocs, BankStatementBillAllocation{
				BillID:      alloc.BillID,
				AmountCents: alloc.AmountCents,
			})
			applications = append(applications, BillPaymentApplicationInput{
				BillID:      alloc.BillID,
				AmountCents: alloc.AmountCents,
			})
		}
		if allocSum != absAmount {
			return BankStatementLineRecordResult{}, fmt.Errorf(
				"%w: the amounts applied (%d) must add up to the transaction total (%d)",
				ErrInvalidBankStatementImport,
				int64(allocSum),
				int64(absAmount),
			)
		}
	} else {
		billPubID := *input.BillID
		billRec, billType, openCents, vErr := validateBillSettleable(billPubID)
		if vErr != nil {
			return BankStatementLineRecordResult{}, vErr
		}
		billNo := strings.TrimSpace(billRec.GetString("bill_no"))
		if billNo == "" {
			billNo = fmt.Sprintf("#%d", billPubID)
		}
		if int64(absAmount) > openCents {
			return BankStatementLineRecordResult{}, fmt.Errorf(
				"%w: bill %s remaining balance (%d) no longer covers this amount (%d)",
				ErrBankStatementImportConflict,
				billNo,
				openCents,
				int64(absAmount),
			)
		}
		if int64(absAmount) < openCents {
			return BankStatementLineRecordResult{}, fmt.Errorf(
				"%w: bill %s remaining balance (%d) no longer matches this amount (%d)",
				ErrInvalidBankStatementImport,
				billNo,
				openCents,
				int64(absAmount),
			)
		}
		singleBillRec = billRec
		paymentType = billType
		applications = []BillPaymentApplicationInput{{
			BillID:      billPubID,
			AmountCents: absAmount,
		}}
	}

	// Verify required currency-specific payable control account exists before any writes.
	book, err := loadAccountBook(ctx, txApp, company.Id)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	if _, ctrlErr := resolveBillControlAccountInTx(txApp, company, book, paymentType, paymentCurrency); ctrlErr != nil {
		return BankStatementLineRecordResult{}, mapBillPaymentRecordError(ctrlErr)
	}

	// Period lock_date / warn_date check (matching direct journal branch).
	warnCheck, periodErr := checkPeriodDates(company, []DateOnly{txnDate}, input.ConfirmWarnings)
	if periodErr != nil {
		return BankStatementLineRecordResult{}, periodErr
	}

	memo := strings.TrimSpace(lineRec.GetString("description"))
	if memo == "" {
		memo = defaultBankStatementRecordMemo
	}
	ref := strings.TrimSpace(lineRec.GetString("reference"))
	if ref == "" {
		ref = strings.TrimSpace(lineRec.GetString("check_number"))
	}
	ref = truncateRunes(ref, bankStatementRecordReferenceMaxRunes)

	// The amount is in the statement bank account's currency (already verified
	// to equal every applied bill's currency), matching Laravel RecordStatementLine.
	paymentRec, err := saveBillPaymentInTx(txApp, tenant, BillPaymentInput{
		ContactID:         contactPubID,
		PaymentType:       paymentType,
		PaymentDate:       string(txnDate),
		PaidFromAccountID: bankAccPubID,
		Reference:         ref,
		AmountCents:       absAmount,
		CurrencyCode:      paymentCurrency,
		Memo:              memo,
		Applications:      applications,
	})
	if err != nil {
		return BankStatementLineRecordResult{}, mapBillPaymentRecordError(err)
	}

	posted, err := postBillPaymentInTx(ctx, txApp, tenant, paymentRec, billPaymentPostOptions{
		nowUTC:             nowUTC,
		warnCheck:          warnCheck,
		writeJournalOutbox: true,
	})
	if err != nil {
		return BankStatementLineRecordResult{}, mapBillPaymentRecordError(err)
	}

	// Stamp bank_statement_lines record (matching RecordStatementLine.php lines 130-141).
	if categoryAcc != nil {
		lineRec.Set("suggested_account", categoryAcc.Id)
	}
	lineRec.Set("suggested_contact", contactRec.Id)
	if explicitAllocations {
		lineRec.Set("suggested_bill", "")
		lineRec.Set("suggested_bill_allocations", normalizedAllocs)
	} else {
		lineRec.Set("suggested_bill", singleBillRec.Id)
		lineRec.Set("suggested_bill_allocations", nil)
	}
	// A bill already carries its tax; clear any tax suggestions.
	lineRec.Set("suggested_tax_code", "")
	lineRec.Set("suggested_secondary_tax_code", "")
	if strings.TrimSpace(lineRec.GetString("suggestion_source")) == "" {
		lineRec.Set("suggestion_source", StatementSuggestionSourceUser)
	}
	lineRec.Set("created_journal_entry", posted.JournalEntryRec.Id)
	lineRec.Set("matched_journal_line", posted.BankJournalLineRec.Id)
	lineRec.Set("match_status", StatementLineMatchStatusCreated)
	lineRec.Set("has_match_confidence", false)
	lineRec.Set("match_confidence", 0)
	if prevStatus == StatementLineMatchStatusSuggested {
		lineRec.Set("match_reason", "")
	}
	if err := txApp.Save(lineRec); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("update recorded bank statement line %d: %w", linePubID, err)
	}

	createdCount, err := countCreatedLinesOnImportInTx(txApp, company.Id, impRec.Id)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	impRec.Set("created_count", createdCount)
	if err := txApp.Save(impRec); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("update bank statement import %d created_count: %w", importPubID, err)
	}

	recordAuditPayload := map[string]any{
		"branch":                   BankStatementRecordBranchBillPayment,
		"public_id":                linePubID,
		"bank_statement_import_id": importPubID,
		"bank_account_id":          bankAccPubID,
		"contact_id":               contactPubID,
		"bill_payment_id":          posted.PaymentPublicID,
		"bill_payment_no":          posted.PaymentNo,
		"payment_type":             posted.PaymentType,
		"applications":             posted.Applications,
		"previous_match_status":    prevStatus,
		"journal_entry_id":         posted.JournalEntryPublicID,
		"journal_entry_no":         posted.JournalEntryNo,
		"bank_journal_line_id":     posted.BankJournalLinePublicID,
		"contra_journal_line_id":   posted.ContraJournalLinePubID,
		"entry_date":               string(txnDate),
		"amount_cents":             int64(amountCents),
		"home_amount_cents":        int64(posted.HomeAmountCents),
		"account_currency":         accountCurrency,
		"home_currency":            homeCurrency,
	}
	if posted.FXRate != "" {
		recordAuditPayload["fx_rate"] = posted.FXRate
		recordAuditPayload["realized_fx_gain_loss_cents"] = posted.RealizedFXCents
	}
	if singleBillRec != nil && input.BillID != nil {
		recordAuditPayload["bill_id"] = *input.BillID
	}
	if categoryAcc != nil {
		if catPubID, cErr := int64FromRecord(categoryAcc, "public_id"); cErr == nil {
			recordAuditPayload["category_account_id"] = catPubID
		}
	}
	attachWarningAudit(recordAuditPayload, warnCheck)
	if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementLine, auditActionBankStatementLineRecorded, lineRec.Id, recordAuditPayload); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	lineRes, err := buildBankStatementLineResult(txApp, company.Id, importPubID, bankAccPubID, lineRec)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	bpID := posted.PaymentPublicID
	return BankStatementLineRecordResult{
		Line:                lineRes,
		ImportID:            importPubID,
		JournalEntryID:      posted.JournalEntryPublicID,
		JournalEntryNo:      posted.JournalEntryNo,
		BankJournalLineID:   posted.BankJournalLinePublicID,
		ContraJournalLineID: posted.ContraJournalLinePubID,
		BillPaymentID:       &bpID,
		BillPaymentNo:       posted.PaymentNo,
		EntryDate:           string(txnDate),
		AccountCurrency:     accountCurrency,
		HomeCurrency:        homeCurrency,
		AmountCents:         amountCents,
		HomeAmountCents:     posted.HomeAmountCents,
		FXRate:              posted.FXRate,
	}, nil
}

func mapBillPaymentRecordError(err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, ErrPeriodLocked), errors.Is(err, ErrWarningConfirmation),
		errors.Is(err, ErrMissingExchangeRate), errors.Is(err, ErrInvalidExchangeRate),
		errors.Is(err, ErrInvalidBankStatementImport), errors.Is(err, ErrBankStatementImportConflict),
		errors.Is(err, ErrAmountRange):
		return err
	case errors.Is(err, ErrDocumentConflict):
		return fmt.Errorf("%w: %v", ErrBankStatementImportConflict, err)
	case errors.Is(err, ErrInvalidDocument), errors.Is(err, ErrDocumentNotFound):
		return fmt.Errorf("%w: %v", ErrInvalidBankStatementImport, err)
	default:
		return err
	}
}

// recordBankStatementLineExpenseInTx executes Laravel RecordStatementLine's
// vendor and/or taxed expense branch inside the caller's Banking-authorized
// transaction for home- and foreign-currency committed imports.
//
// Uses explicit expenses / expense_lines persistence (saveExpenseInTx) and
// shared ledger posting, FX rate locking/rounding, and tax primitives
// (postExpenseInTx) on txApp so any failure rolls back all expense, journal,
// balance, contact-default, statement line, import counter, audit, and outbox
// writes atomically.
func recordBankStatementLineExpenseInTx(
	ctx context.Context,
	txApp core.App,
	tenant *access.AuthorizedTenant,
	lineRec *core.Record,
	linePubID int64,
	impRec *core.Record,
	importPubID int64,
	bankAcc *core.Record,
	bankAccPubID int64,
	categoryAcc *core.Record,
	contactRec *core.Record,
	prevStatus string,
	amountCents Cents,
	absAmount Cents,
	txnDate DateOnly,
	homeCurrency string,
	accountCurrency string,
	isForeign bool,
	input BankStatementLineRecordInput,
	nowUTC time.Time,
) (BankStatementLineRecordResult, error) {
	company := tenant.Company
	_ = isForeign

	// Category check (RecordStatementLine::requireCategory + StatementLineCurrencyGuard).
	if categoryAcc == nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("%w: choose a category for this transaction", ErrInvalidBankStatementImport)
	}
	if err := validateExpenseLineAccountCurrency(homeCurrency, accountCurrency, categoryAcc); err != nil {
		return BankStatementLineRecordResult{}, mapExpenseRecordError(err)
	}
	catPubID, err := int64FromRecord(categoryAcc, "public_id")
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	// Resolve and validate purchase-usable tax codes (promoting lone secondary
	// to primary, matching RecordStatementLine::resolveTaxCodes).
	primaryTax, secondaryTax, err := resolveRecordStatementPurchaseTaxCodesInTx(
		txApp,
		company.Id,
		input.TaxCodeID,
		input.SecondaryTaxCodeID,
	)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	// Period lock_date / warn_date check (matching direct journal and bill-payment branches).
	warnCheck, periodErr := checkPeriodDates(company, []DateOnly{txnDate}, input.ConfirmWarnings)
	if periodErr != nil {
		return BankStatementLineRecordResult{}, periodErr
	}

	memo := strings.TrimSpace(lineRec.GetString("description"))
	if memo == "" {
		memo = defaultBankStatementRecordMemo
	}
	ref := strings.TrimSpace(lineRec.GetString("reference"))
	if ref == "" {
		ref = strings.TrimSpace(lineRec.GetString("check_number"))
	}
	ref = truncateRunes(ref, bankStatementRecordReferenceMaxRunes)

	var (
		payeeContactPubID *int64
		contactRecID      string
		payeeName         = memo
	)
	if contactRec != nil {
		cPubID, cErr := int64FromRecord(contactRec, "public_id")
		if cErr != nil {
			return BankStatementLineRecordResult{}, cErr
		}
		payeeContactPubID = &cPubID
		contactRecID = contactRec.Id
		if dn := strings.TrimSpace(contactRec.GetString("display_name")); dn != "" {
			payeeName = dn
		}
	}

	var primaryTaxPubID, secondaryTaxPubID *int64
	if primaryTax != nil {
		id, idErr := int64FromRecord(primaryTax, "public_id")
		if idErr != nil {
			return BankStatementLineRecordResult{}, idErr
		}
		primaryTaxPubID = &id
	}
	if secondaryTax != nil {
		id, idErr := int64FromRecord(secondaryTax, "public_id")
		if idErr != nil {
			return BankStatementLineRecordResult{}, idErr
		}
		secondaryTaxPubID = &id
	}

	expenseRec, _, err := saveExpenseInTx(txApp, tenant, expenseSaveInput{
		PaymentAccountID: bankAccPubID,
		Reference:        ref,
		ExpenseDate:      string(txnDate),
		PayeeContactID:   payeeContactPubID,
		PayeeName:        payeeName,
		Memo:             memo,
		Lines: []expenseLineSaveInput{{
			AccountID:          catPubID,
			Description:        memo,
			AmountCents:        absAmount, // the gross statement amount
			TaxCodeID:          primaryTaxPubID,
			SecondaryTaxCodeID: secondaryTaxPubID,
			AmountIncludesTax:  primaryTax != nil,
		}},
	}, nil)
	if err != nil {
		return BankStatementLineRecordResult{}, mapExpenseRecordError(err)
	}

	posted, err := postExpenseInTx(ctx, txApp, tenant, expenseRec, expensePostOptions{
		nowUTC:             nowUTC,
		warnCheck:          warnCheck,
		writeJournalOutbox: true,
	})
	if err != nil {
		return BankStatementLineRecordResult{}, mapExpenseRecordError(err)
	}

	// Remember vendor defaults when the vendor had none (matching
	// RecordStatementLine::rememberVendorDefaults; existing defaults are never
	// overwritten).
	rememberDefaults := input.RememberVendorDefault == nil || *input.RememberVendorDefault
	if rememberDefaults && contactRec != nil {
		if err := rememberVendorDefaultsInTx(txApp, contactRec, categoryAcc, primaryTax); err != nil {
			return BankStatementLineRecordResult{}, err
		}
	}

	// Stamp bank_statement_lines record (matching RecordStatementLine.php lines 130-141).
	lineRec.Set("suggested_account", categoryAcc.Id)
	lineRec.Set("suggested_contact", contactRecID)
	lineRec.Set("suggested_bill", "")
	lineRec.Set("suggested_bill_allocations", nil)
	if primaryTax != nil {
		lineRec.Set("suggested_tax_code", primaryTax.Id)
	} else {
		lineRec.Set("suggested_tax_code", "")
	}
	if secondaryTax != nil {
		lineRec.Set("suggested_secondary_tax_code", secondaryTax.Id)
	} else {
		lineRec.Set("suggested_secondary_tax_code", "")
	}
	if strings.TrimSpace(lineRec.GetString("suggestion_source")) == "" {
		lineRec.Set("suggestion_source", StatementSuggestionSourceUser)
	}
	lineRec.Set("created_journal_entry", posted.JournalEntryRec.Id)
	lineRec.Set("matched_journal_line", posted.BankJournalLineRec.Id)
	lineRec.Set("match_status", StatementLineMatchStatusCreated)
	lineRec.Set("has_match_confidence", false)
	lineRec.Set("match_confidence", 0)
	if prevStatus == StatementLineMatchStatusSuggested {
		lineRec.Set("match_reason", "")
	}
	if err := txApp.Save(lineRec); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("update recorded bank statement line %d: %w", linePubID, err)
	}

	createdCount, err := countCreatedLinesOnImportInTx(txApp, company.Id, impRec.Id)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}
	impRec.Set("created_count", createdCount)
	if err := txApp.Save(impRec); err != nil {
		return BankStatementLineRecordResult{}, fmt.Errorf("update bank statement import %d created_count: %w", importPubID, err)
	}

	recordAuditPayload := map[string]any{
		"branch":                   BankStatementRecordBranchExpense,
		"public_id":                linePubID,
		"bank_statement_import_id": importPubID,
		"bank_account_id":          bankAccPubID,
		"category_account_id":      catPubID,
		"expense_id":               posted.ExpensePublicID,
		"net_amount_cents":         int64(posted.NetAmountCents),
		"tax_cents":                int64(posted.TaxCents),
		"secondary_tax_cents":      int64(posted.SecondaryTaxCents),
		"previous_match_status":    prevStatus,
		"journal_entry_id":         posted.JournalEntryPublicID,
		"journal_entry_no":         posted.JournalEntryNo,
		"bank_journal_line_id":     posted.BankJournalLinePublicID,
		"contra_journal_line_id":   posted.ContraJournalLinePubID,
		"entry_date":               string(txnDate),
		"amount_cents":             int64(amountCents),
		"home_amount_cents":        int64(posted.HomeAmountCents),
		"account_currency":         accountCurrency,
		"home_currency":            homeCurrency,
	}
	if posted.FXRate != "" {
		recordAuditPayload["fx_rate"] = posted.FXRate
	}
	if payeeContactPubID != nil {
		recordAuditPayload["contact_id"] = *payeeContactPubID
	}
	if primaryTaxPubID != nil {
		recordAuditPayload["tax_code_id"] = *primaryTaxPubID
	}
	if secondaryTaxPubID != nil {
		recordAuditPayload["secondary_tax_code_id"] = *secondaryTaxPubID
	}
	attachWarningAudit(recordAuditPayload, warnCheck)
	if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementLine, auditActionBankStatementLineRecorded, lineRec.Id, recordAuditPayload); err != nil {
		return BankStatementLineRecordResult{}, err
	}

	lineRes, err := buildBankStatementLineResult(txApp, company.Id, importPubID, bankAccPubID, lineRec)
	if err != nil {
		return BankStatementLineRecordResult{}, err
	}

	expID := posted.ExpensePublicID
	return BankStatementLineRecordResult{
		Line:                lineRes,
		ImportID:            importPubID,
		JournalEntryID:      posted.JournalEntryPublicID,
		JournalEntryNo:      posted.JournalEntryNo,
		BankJournalLineID:   posted.BankJournalLinePublicID,
		ContraJournalLineID: posted.ContraJournalLinePubID,
		ExpenseID:           &expID,
		EntryDate:           string(txnDate),
		AccountCurrency:     accountCurrency,
		HomeCurrency:        homeCurrency,
		AmountCents:         amountCents,
		HomeAmountCents:     posted.HomeAmountCents,
		FXRate:              posted.FXRate,
	}, nil
}

// rememberVendorDefaultsInTx mirrors RecordStatementLine::rememberVendorDefaults().
// Existing defaults are never overwritten, and only item-selectable active
// accounts (excluding equity and AR/AP/Undeposited Funds control accounts) are
// stored as default_expense_account.
func rememberVendorDefaultsInTx(
	txApp core.App,
	contactRec *core.Record,
	categoryAcc *core.Record,
	primaryTax *core.Record,
) error {
	changed := false
	if strings.TrimSpace(contactRec.GetString("default_expense_account")) == "" && isAccountSelectableForItemAccount(categoryAcc) {
		contactRec.Set("default_expense_account", categoryAcc.Id)
		changed = true
	}
	if primaryTax != nil && strings.TrimSpace(contactRec.GetString("default_tax_code")) == "" {
		contactRec.Set("default_tax_code", primaryTax.Id)
		changed = true
	}
	if !changed {
		return nil
	}
	if err := txApp.Save(contactRec); err != nil {
		return fmt.Errorf("remember vendor defaults for contact %s: %w", contactRec.Id, err)
	}
	return nil
}

func mapExpenseRecordError(err error) error {
	if err == nil {
		return nil
	}
	var branchErr *BankStatementRecordBranchError
	if errors.As(err, &branchErr) {
		return err
	}
	switch {
	case errors.Is(err, ErrPeriodLocked), errors.Is(err, ErrWarningConfirmation),
		errors.Is(err, ErrTaxPeriodFiled),
		errors.Is(err, ErrMissingExchangeRate), errors.Is(err, ErrInvalidExchangeRate),
		errors.Is(err, ErrInvalidBankStatementImport), errors.Is(err, ErrBankStatementImportConflict),
		errors.Is(err, ErrAmountRange), errors.Is(err, ErrInvalidDecimal):
		return err
	case errors.Is(err, ErrDocumentConflict):
		return fmt.Errorf("%w: %v", ErrBankStatementImportConflict, err)
	case errors.Is(err, ErrInvalidDocument), errors.Is(err, ErrDocumentNotFound):
		return fmt.Errorf("%w: %v", ErrInvalidBankStatementImport, err)
	default:
		return err
	}
}

// ---------------------------------------------------------------------------
// Internal lookup, guard, and idempotency replay helpers
// ---------------------------------------------------------------------------

func findBankStatementLineByPublicID(app core.App, companyID string, publicID int64) (*core.Record, error) {
	if publicID <= 0 || publicID > MaxSafeCents {
		return nil, ErrBankStatementLineNotFound
	}
	rec, err := findCompanyRecordByPublicID(app, CollectionBankStatementLines, companyID, publicID)
	if err != nil {
		if errors.Is(err, ErrDocumentNotFound) {
			return nil, ErrBankStatementLineNotFound
		}
		return nil, err
	}
	return rec, nil
}

func resolveRecordStatementCategoryAccountInTx(txApp core.App, companyID string, accountPublicID int64) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionAccounts,
		"company = {:company} && public_id = {:id}",
		dbx.Params{"company": companyID, "id": accountPublicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: that category is not available — choose another", ErrInvalidBankStatementImport)
		}
		return nil, fmt.Errorf("lookup statement category account %d: %w", accountPublicID, err)
	}
	if err := validateAccountEligibility(rec, companyID, true); err != nil {
		return nil, fmt.Errorf("%w: that category is not available — choose another", ErrInvalidBankStatementImport)
	}
	switch strings.TrimSpace(rec.GetString("subtype")) {
	case "accounts_receivable", "accounts_payable", "undeposited_funds":
		return nil, fmt.Errorf("%w: that category is not available — choose another", ErrInvalidBankStatementImport)
	}
	return rec, nil
}

func resolveRecordStatementContactInTx(txApp core.App, companyID string, contactPublicID int64) (*core.Record, error) {
	rec, err := txApp.FindFirstRecordByFilter(
		CollectionContacts,
		"company = {:company} && public_id = {:id} && deleted_at = ''",
		dbx.Params{"company": companyID, "id": contactPublicID},
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: that contact no longer exists — choose another", ErrInvalidBankStatementImport)
		}
		return nil, fmt.Errorf("lookup statement contact %d: %w", contactPublicID, err)
	}
	if !rec.GetDateTime("deleted_at").IsZero() || strings.TrimSpace(rec.GetString("deleted_at")) != "" {
		return nil, fmt.Errorf("%w: that contact no longer exists — choose another", ErrInvalidBankStatementImport)
	}
	return rec, nil
}

func isJournalLineClearedOrReconciledInTx(txApp core.App, companyID, journalLineRecID string) (bool, error) {
	jl, err := txApp.FindRecordById(CollectionJournalLines, journalLineRecID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, fmt.Errorf("load journal line %s for reconciled check: %w", journalLineRecID, err)
	}
	if jl.GetString("company") != companyID {
		return true, nil
	}
	if !jl.GetDateTime("cleared_at").IsZero() || strings.TrimSpace(jl.GetString("cleared_at")) != "" {
		return true, nil
	}
	if recID := strings.TrimSpace(jl.GetString("bank_reconciliation")); recID != "" {
		return isBankReconciliationLocked(txApp, companyID, recID)
	}
	return false, nil
}

func ensureFingerprintNotAlreadyPostedOrMatchedInTx(
	txApp core.App,
	companyID string,
	bankAccountRecID string,
	currentLineRecID string,
	currentLinePubID int64,
	fingerprint string,
) error {
	var conflictPubID int64
	err := txApp.DB().NewQuery(`
		SELECT l.public_id
		FROM ` + CollectionBankStatementLines + ` AS l
		INNER JOIN ` + CollectionBankStatementImports + ` AS i
		        ON i.id = l.bank_statement_import
		       AND i.company = l.company
		WHERE l.company = {:company}
		  AND l.account = {:account}
		  AND l.id != {:line_id}
		  AND l.fingerprint = {:fp}
		  AND i.status = {:committed}
		  AND (
		      l.match_status IN ({:matched}, {:created})
		      OR l.created_journal_entry != ''
		  )
		LIMIT 1
	`).Bind(dbx.Params{
		"company":   companyID,
		"account":   bankAccountRecID,
		"line_id":   currentLineRecID,
		"fp":        fingerprint,
		"committed": BankStatementImportStatusCommitted,
		"matched":   StatementLineMatchStatusMatched,
		"created":   StatementLineMatchStatusCreated,
	}).Row(&conflictPubID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("check duplicate statement fingerprint for line %d: %w", currentLinePubID, err)
	}
	return fmt.Errorf(
		"%w: statement line %d duplicates statement line %d which is already matched or recorded",
		ErrBankStatementImportConflict,
		currentLinePubID,
		conflictPubID,
	)
}

func countCreatedLinesOnImportInTx(txApp core.App, companyID, importRecID string) (int, error) {
	var count int
	if err := txApp.DB().NewQuery(`
		SELECT COUNT(*)
		FROM ` + CollectionBankStatementLines + `
		WHERE company = {:company}
		  AND bank_statement_import = {:imp}
		  AND match_status = {:created}
	`).Bind(dbx.Params{
		"company": companyID,
		"imp":     importRecID,
		"created": StatementLineMatchStatusCreated,
	}).Row(&count); err != nil {
		return 0, fmt.Errorf("count created bank statement lines: %w", err)
	}
	return count, nil
}

func replayBankStatementLineRecordInTx(
	txApp core.App,
	companyID string,
	receipt bankStatementLineRecordReceipt,
) (BankStatementLineRecordResult, error) {
	lineRes := receipt.LineSnapshot
	if receipt.StatementLineID > 0 {
		lineRec, err := findBankStatementLineByPublicID(txApp, companyID, receipt.StatementLineID)
		if err == nil {
			built, buildErr := buildBankStatementLineResult(txApp, companyID, receipt.ImportID, receipt.LineSnapshot.AccountID, lineRec)
			if buildErr != nil {
				return BankStatementLineRecordResult{}, buildErr
			}
			lineRes = built
		} else if !errors.Is(err, ErrBankStatementLineNotFound) {
			return BankStatementLineRecordResult{}, err
		}
	}

	var bpID *int64
	if receipt.BillPaymentID != nil {
		v := *receipt.BillPaymentID
		bpID = &v
	}
	var expID *int64
	if receipt.ExpenseID != nil {
		v := *receipt.ExpenseID
		expID = &v
	}

	return BankStatementLineRecordResult{
		Line:                lineRes,
		ImportID:            receipt.ImportID,
		JournalEntryID:      receipt.JournalEntryID,
		JournalEntryNo:      receipt.JournalEntryNo,
		BankJournalLineID:   receipt.BankJournalLineID,
		ContraJournalLineID: receipt.ContraJournalLineID,
		BillPaymentID:       bpID,
		BillPaymentNo:       receipt.BillPaymentNo,
		ExpenseID:           expID,
		EntryDate:           receipt.EntryDate,
		AccountCurrency:     receipt.AccountCurrency,
		HomeCurrency:        receipt.HomeCurrency,
		AmountCents:         receipt.AmountCents,
		HomeAmountCents:     receipt.HomeAmountCents,
		FXRate:              receipt.FXRate,
		Replayed:            true,
	}, nil
}
