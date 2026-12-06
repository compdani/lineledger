package ledger

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"ganigeorgiev.com/pocketbase/dbx"
	"github.com/compdani/lineledger/internal/access"
)

// BankStatementOpenBillResult is the narrow projection of one open bill the
// staff bill selector may offer for a committed statement outflow. ID is the
// bill's company-scoped public id; OpenBalanceCents is the live remaining
// balance after posted bill-payment applications.
type BankStatementOpenBillResult struct {
	ID               int64  `json:"id"`
	BillNo           string `json:"bill_no"`
	BillType         string `json:"bill_type"`
	DueDate          string `json:"due_date"`
	OpenBalanceCents Cents  `json:"open_balance_cents"`
}

// ListBankStatementLineOpenBills returns every open vendor bill and/or employee
// reimbursement this explicit payee may settle from one committed statement
// outflow. It is read-only and mirrors the eligibility checks used by
// RecordBankStatementLine's bill-payment branch:
//
//   - live tenant and Banking read authorization;
//   - committed import, reviewable line status, not already recorded, and the
//     same bank/credit-card account ownership checks;
//   - an outflow statement amount and an explicit, live contact;
//   - vendor bills only for vendor contacts and reimbursements only for
//     employee contacts, with the same defensive bill-currency check;
//   - posted/partial, non-deleted bills with a positive live open balance,
//     including partially paid bills;
//   - company-scoped public ids and oldest due date first.
//
// It never matches, records, or writes anything. A payee who cannot be paid or
// a foreign-currency bank account yields an empty list; structurally ineligible
// statement lines (including non-outflows) return the same conflicts as the
// recording branch.
func (s *Service) ListBankStatementLineOpenBills(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	statementLinePublicID int64,
	contactPublicID int64,
) ([]BankStatementOpenBillResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	if err := ctxErr(ctx); err != nil {
		return nil, err
	}
	if statementLinePublicID <= 0 || statementLinePublicID > MaxSafeCents {
		return nil, ErrBankStatementLineNotFound
	}
	if contactPublicID <= 0 || contactPublicID > MaxSafeCents {
		return nil, fmt.Errorf("%w: choose the payee before listing open bills", ErrInvalidBankStatementImport)
	}

	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return nil, err
	}
	company := tenant.Company
	out := make([]BankStatementOpenBillResult, 0)

	lineRec, err := findBankStatementLineByPublicID(s.app, company.Id, statementLinePublicID)
	if err != nil {
		return nil, err
	}
	linePubID, err := int64FromRecord(lineRec, "public_id")
	if err != nil {
		return nil, err
	}

	impRecID := strings.TrimSpace(lineRec.GetString("bank_statement_import"))
	impRec, err := s.app.FindRecordById(CollectionBankStatementImports, impRecID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: statement import for line %d no longer exists", ErrBankStatementImportConflict, linePubID)
		}
		return nil, fmt.Errorf("load bank statement import %s: %w", impRecID, err)
	}
	if impRec.GetString("company") != company.Id {
		return nil, ErrBankStatementLineNotFound
	}
	importPubID, err := int64FromRecord(impRec, "public_id")
	if err != nil {
		return nil, err
	}

	// Only committed imports hand lines to the For Review queue; staged lines
	// remain zero-posting until commit, so they have no bill selector.
	importStatus := strings.TrimSpace(impRec.GetString("status"))
	if importStatus != BankStatementImportStatusCommitted {
		return nil, fmt.Errorf(
			"%w: statement import %d in status %q must be committed before listing open bills",
			ErrBankStatementImportConflict,
			importPubID,
			importStatus,
		)
	}

	// Same already-recorded / review-status eligibility as the recording branch.
	if strings.TrimSpace(lineRec.GetString("created_journal_entry")) != "" {
		return nil, fmt.Errorf("%w: statement line %d has already been added to the books", ErrBankStatementImportConflict, linePubID)
	}
	prevStatus := strings.TrimSpace(lineRec.GetString("match_status"))
	existingMatchedJL := strings.TrimSpace(lineRec.GetString("matched_journal_line"))
	switch prevStatus {
	case StatementLineMatchStatusUnmatched:
		if existingMatchedJL != "" {
			return nil, fmt.Errorf("%w: unmatched statement line %d has a stale matched journal line link", ErrBankStatementImportConflict, linePubID)
		}
	case StatementLineMatchStatusSuggested:
		// Suggested lines can be recorded (replacing the suggestion), so their
		// open bills are still selectable.
	case StatementLineMatchStatusCreated:
		return nil, fmt.Errorf("%w: statement line %d has already been marked as created", ErrBankStatementImportConflict, linePubID)
	case StatementLineMatchStatusMatched:
		return nil, fmt.Errorf("%w: statement line %d is already matched to an existing journal line", ErrBankStatementImportConflict, linePubID)
	case StatementLineMatchStatusDuplicate:
		return nil, fmt.Errorf("%w: statement line %d is marked as a duplicate", ErrBankStatementImportConflict, linePubID)
	case StatementLineMatchStatusIgnored:
		return nil, fmt.Errorf("%w: statement line %d is ignored", ErrBankStatementImportConflict, linePubID)
	default:
		return nil, fmt.Errorf("%w: statement line %d has unsupported match_status %q", ErrInvalidBankStatementImport, linePubID, prevStatus)
	}

	// Bank/credit-card account ownership and eligibility, matching the
	// recording branch because both determine the payable currency.
	bankAccRecID := strings.TrimSpace(impRec.GetString("account"))
	if strings.TrimSpace(lineRec.GetString("account")) != bankAccRecID {
		return nil, fmt.Errorf("%w: statement line %d account does not match import %d", ErrBankStatementImportConflict, linePubID, importPubID)
	}
	bankAcc, err := s.app.FindRecordById(CollectionAccounts, bankAccRecID)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: statement bank account is no longer available", ErrBankStatementImportConflict)
		}
		return nil, fmt.Errorf("load statement bank account %s: %w", bankAccRecID, err)
	}
	if err := validateAccountEligibility(bankAcc, company.Id, true); err != nil {
		return nil, fmt.Errorf("%w: statement bank account is unavailable: %v", ErrBankStatementImportConflict, err)
	}
	bankSubtype := strings.TrimSpace(bankAcc.GetString("subtype"))
	if bankSubtype != "bank" && bankSubtype != "credit_card" {
		return nil, fmt.Errorf("%w: account subtype %q is not bank or credit_card", ErrInvalidBankStatementImport, bankSubtype)
	}

	amountCents, err := CentsFromRecord(lineRec.GetFloat("amount_cents"))
	if err != nil {
		return nil, err
	}
	if amountCents == 0 {
		return nil, fmt.Errorf("%w: statement line %d amount_cents must be non-zero", ErrInvalidBankStatementImport, linePubID)
	}
	if amountCents > 0 {
		return nil, fmt.Errorf("%w: a bill can only be paid by money going out", ErrInvalidBankStatementImport)
	}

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

	// Statement currency parity is part of line eligibility for recording.
	var meta BankStatementImportParseMeta
	if rawMeta := strings.TrimSpace(impRec.GetString("parse_meta")); rawMeta != "" && rawMeta != "null" {
		if err := json.Unmarshal([]byte(rawMeta), &meta); err != nil {
			return nil, fmt.Errorf("%w: invalid staged statement metadata", ErrBankStatementImportConflict)
		}
	}
	if stmtCurrency := strings.ToUpper(strings.TrimSpace(meta.Currency)); stmtCurrency != "" && stmtCurrency != accountCurrency {
		return nil, fmt.Errorf("%w: statement currency %s does not match account currency %s", ErrInvalidBankStatementImport, stmtCurrency, accountCurrency)
	}

	// Explicit payee, resolved with the same tenant-scoped helper as recording.
	contactRec, err := resolveRecordStatementContactInTx(s.app, company.Id, contactPublicID)
	if err != nil {
		return nil, err
	}

	// A payee can only settle bills of the kinds their roles allow. Employee
	// reimbursements are always settled in the company home currency, so a
	// foreign-currency statement account only offers vendor bills.
	eligibleTypes := make(map[string]struct{}, 2)
	if contactRec.GetBool("is_vendor") {
		eligibleTypes["vendor"] = struct{}{}
	}
	if !isForeign && contactRec.GetBool("is_employee") {
		eligibleTypes["employee_reimbursement"] = struct{}{}
	}
	if len(eligibleTypes) == 0 {
		return out, nil
	}

	bills, err := s.app.FindRecordsByFilter(
		CollectionBills,
		"company = {:company} && contact = {:contact} && (status = {:posted} || status = {:partial}) && deleted_at = ''",
		"due_date,public_id",
		0,
		0,
		dbx.Params{
			"company": company.Id,
			"contact": contactRec.Id,
			"posted":  "posted",
			"partial": "partial",
		},
	)
	if err != nil {
		return nil, fmt.Errorf("list open bills for statement line %d: %w", linePubID, err)
	}

	for _, billRec := range bills {
		if isRecordSoftDeleted(billRec) {
			continue
		}
		billType := normalizedBillType(billRec.GetString("bill_type"))
		if _, ok := eligibleTypes[billType]; !ok {
			continue
		}
		billPubID, err := int64FromRecord(billRec, "public_id")
		if err != nil {
			return nil, err
		}
		// Exact currency parity matching Laravel OpenBillMatcher::currencyCompatible:
		// the bill's currency must equal the statement bank account's currency.
		billCurrency := effectiveBillCurrency(company, billRec)
		if billCurrency != accountCurrency {
			continue
		}
		if isForeign {
			if _, ok := NormalizeFXRate(strings.TrimSpace(billRec.GetString("fx_rate"))); !ok {
				continue
			}
		} else {
			if err := ensureBillIsHomeCurrencyForPayment(s.app, company, billRec); err != nil {
				continue
			}
		}
		openCents, _, err := billOpenBalanceCentsInTx(s.app, company.Id, billRec)
		if err != nil {
			return nil, err
		}
		if openCents <= 0 {
			continue
		}
		out = append(out, BankStatementOpenBillResult{
			ID:               billPubID,
			BillNo:           strings.TrimSpace(billRec.GetString("bill_no")),
			BillType:         billType,
			DueDate:          strings.TrimSpace(billRec.GetString("due_date")),
			OpenBalanceCents: Cents(openCents),
		})
	}

	return out, nil
}
