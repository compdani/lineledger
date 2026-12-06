package ledger

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/auth"
)

// BankStatementReviewLine is one committed statement line waiting in the For
// Review queue, with the account and import it came from.
type BankStatementReviewLine struct {
	BankStatementLineResult
	ImportStatus    string `json:"import_status"`
	AccountName     string `json:"account_name"`
	AccountCode     string `json:"account_code"`
	CurrencyCode    string `json:"currency_code,omitempty"`
	CoveredRuleID   *int64 `json:"covered_rule_id,omitempty"`
	CoveredRuleName string `json:"covered_rule_name,omitempty"`
}

// BankStatementTransferPair is two review lines that look like the two legs of
// one inter-account transfer.
type BankStatementTransferPair struct {
	OutID          int64  `json:"out_id"`
	InID           int64  `json:"in_id"`
	OutAccountID   int64  `json:"out_account_id"`
	InAccountID    int64  `json:"in_account_id"`
	OutAccountName string `json:"out_account_name"`
	InAccountName  string `json:"in_account_name"`
	AmountCents    Cents  `json:"amount_cents"`
	TxnDate        string `json:"txn_date"`
	DaysApart      int    `json:"days_apart"`
}

var bankStatementReviewAuth = access.CompanyAuthOptions{
	AllowedAudiences: []access.ActorKind{access.ActorStaff, access.ActorAPIKey},
	AllSections:      []auth.Section{auth.SectionBanking},
	RequiredScopes:   []string{"banking:write"},
}

// ListReviewBankStatementLines returns every committed-import line still
// waiting for review (unmatched or suggested), or the excluded ones when
// showExcluded is true. Staged imports never surface here: their lines post on
// commit, matching Laravel BankStatementLine::scopeForReview.
func (s *Service) ListReviewBankStatementLines(ctx context.Context, actor *access.Principal, companyID string, accountPublicID int64, showExcluded bool) ([]BankStatementReviewLine, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return nil, access.ErrInvalidActor
	}
	tenant, err := s.authorizer.AuthorizeCompanyByID(s.app, actor, companyID, bankStatementImportReadAuthOptions)
	if err != nil {
		return nil, err
	}
	filter := "company = {:company}"
	params := dbx.Params{"company": tenant.Company.Id}
	if showExcluded {
		filter += " && match_status = 'ignored' && created_journal_entry = ''"
	} else {
		filter += " && (match_status = 'unmatched' || match_status = 'suggested') && created_journal_entry = ''"
	}
	if accountPublicID > 0 {
		account, err := findCompanyAccount(s.app, tenant.Company.Id, accountPublicID)
		if err != nil || account == nil {
			return nil, ErrDocumentNotFound
		}
		filter += " && account = {:account}"
		params["account"] = account.Id
	}
	records, err := s.app.FindRecordsByFilter(CollectionBankStatementLines, filter, "txn_date,public_id", 0, 0, params)
	if err != nil {
		return nil, err
	}
	out := make([]BankStatementReviewLine, 0, len(records))
	for _, record := range records {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		importRec, err := s.app.FindRecordById(CollectionBankStatementImports, record.GetString("bank_statement_import"))
		if err != nil || importRec.GetString("company") != tenant.Company.Id {
			continue
		}
		if strings.TrimSpace(importRec.GetString("status")) != BankStatementImportStatusCommitted {
			continue
		}
		accountRec, err := s.app.FindRecordById(CollectionAccounts, record.GetString("account"))
		if err != nil {
			continue
		}
		projected, err := buildBankStatementLineResult(
			s.app,
			tenant.Company.Id,
			lookupRecordPublicID(s.app, CollectionBankStatementImports, importRec.Id),
			lookupRecordPublicID(s.app, CollectionAccounts, accountRec.Id),
			record,
		)
		if err != nil {
			return nil, err
		}
		out = append(out, BankStatementReviewLine{
			BankStatementLineResult: projected,
			ImportStatus:            importRec.GetString("status"),
			AccountName:             accountRec.GetString("name"),
			AccountCode:             accountRec.GetString("code"),
			CurrencyCode:            accountRec.GetString("currency_code"),
		})
	}
	// Highlight lines an active bank rule already covers, mirroring Laravel's
	// ruleCoveredLines() badge. A rule match never posts anything by itself.
	if !showExcluded && len(out) > 0 {
		descriptions := make([]string, len(out))
		for i := range out {
			descriptions[i] = out[i].Description
		}
		matches, matchErr := s.EvaluateBankRules(ctx, actor, companyID, descriptions)
		if matchErr != nil {
			return nil, matchErr
		}
		for _, match := range matches {
			if match.Index < 0 || match.Index >= len(out) {
				continue
			}
			id := match.Rule.ID
			out[match.Index].CoveredRuleID = &id
			out[match.Index].CoveredRuleName = match.Rule.Name
		}
	}
	return out, nil
}

// SetBankStatementLineExcluded ignores (excludes) or restores one review line.
// Ignored lines never post and are not matched by rules or suggestions.
func (s *Service) SetBankStatementLineExcluded(ctx context.Context, actor *access.Principal, companyID string, linePublicID int64, excluded bool) (BankStatementLineResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementLineResult{}, access.ErrInvalidActor
	}
	var out BankStatementLineResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementReviewAuth)
		if err != nil {
			return err
		}
		record, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, linePublicID)
		if err != nil {
			return err
		}
		if record.GetString("created_journal_entry") != "" || record.GetString("matched_journal_line") != "" {
			return fmt.Errorf("%w: the statement line is already on the books", ErrBankStatementImportConflict)
		}
		if err := requireCommittedStatementLine(txApp, tenant.Company.Id, record); err != nil {
			return err
		}
		if excluded {
			record.Set("match_status", StatementLineMatchStatusIgnored)
		} else {
			if record.GetString("match_status") != StatementLineMatchStatusIgnored {
				return fmt.Errorf("%w: only an excluded line can be restored", ErrBankStatementImportConflict)
			}
			record.Set("match_status", StatementLineMatchStatusUnmatched)
			record.Set("match_reason", "")
			record.Set("has_match_confidence", false)
			record.Set("match_confidence", 0)
		}
		if err := txApp.Save(record); err != nil {
			return err
		}
		out, err = buildBankStatementLineResult(txApp, tenant.Company.Id,
			lookupRecordPublicID(txApp, CollectionBankStatementImports, record.GetString("bank_statement_import")),
			lookupRecordPublicID(txApp, CollectionAccounts, record.GetString("account")), record)
		return err
	})
	if err != nil {
		return BankStatementLineResult{}, err
	}
	return out, nil
}

// SuggestBankStatementTransfers finds an outflow and matching inflow of equal
// magnitude on different bank/credit-card accounts in the review queue.
func (s *Service) SuggestBankStatementTransfers(ctx context.Context, actor *access.Principal, companyID string) ([]BankStatementTransferPair, error) {
	lines, err := s.ListReviewBankStatementLines(ctx, actor, companyID, 0, false)
	if err != nil {
		return nil, err
	}
	filtered := make([]BankStatementReviewLine, 0, len(lines))
	for _, line := range lines {
		rec, err := s.app.FindRecordById(CollectionAccounts, recordIDByPublicID(s.app, CollectionAccounts, line.AccountID))
		if err != nil {
			continue
		}
		switch rec.GetString("subtype") {
		case "bank", "credit_card":
			filtered = append(filtered, line)
		}
	}
	outs := make([]BankStatementReviewLine, 0)
	ins := make([]BankStatementReviewLine, 0)
	for _, line := range filtered {
		if line.AmountCents < 0 {
			outs = append(outs, line)
		} else if line.AmountCents > 0 {
			ins = append(ins, line)
		}
	}
	sort.SliceStable(outs, func(i, j int) bool {
		if outs[i].TxnDate != outs[j].TxnDate {
			return outs[i].TxnDate < outs[j].TxnDate
		}
		return outs[i].ID < outs[j].ID
	})
	used := map[int64]bool{}
	pairs := make([]BankStatementTransferPair, 0)
	for _, out := range outs {
		best := -1
		bestDays := 1 << 30
		for index, in := range ins {
			if used[in.ID] || in.AccountID == out.AccountID {
				continue
			}
			if in.AmountCents != -out.AmountCents {
				continue
			}
			if currencyKey(in.CurrencyCode) != currencyKey(out.CurrencyCode) {
				continue
			}
			days := daysApart(in.TxnDate, out.TxnDate)
			if days < 0 {
				days = -days
			}
			if days <= 3 && days < bestDays {
				best, bestDays = index, days
			}
		}
		if best < 0 {
			continue
		}
		in := ins[best]
		used[in.ID] = true
		pairs = append(pairs, BankStatementTransferPair{
			OutID: out.ID, InID: in.ID,
			OutAccountID: out.AccountID, InAccountID: in.AccountID,
			OutAccountName: accountDisplay(out), InAccountName: accountDisplay(in),
			AmountCents: -out.AmountCents, TxnDate: out.TxnDate, DaysApart: bestDays,
		})
	}
	return pairs, nil
}

func accountDisplay(line BankStatementReviewLine) string {
	code := strings.TrimSpace(line.AccountCode)
	name := strings.TrimSpace(line.AccountName)
	if code == "" {
		return name
	}
	return code + " — " + name
}

func currencyKey(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return "USD"
	}
	return value
}

func daysApart(left, right string) int {
	l, err := time.Parse(time.DateOnly, left)
	if err != nil {
		return 1 << 30
	}
	r, err := time.Parse(time.DateOnly, right)
	if err != nil {
		return 1 << 30
	}
	return int(l.Sub(r).Hours() / 24)
}

// RecordBankStatementTransferPair posts the inter-account transfer the review
// pair represents and stamps both statement lines as created against it.
func (s *Service) RecordBankStatementTransferPair(ctx context.Context, actor *access.Principal, companyID string, outPublicID, inPublicID int64) (TransferResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return TransferResult{}, access.ErrInvalidActor
	}
	var result TransferResult
	err := s.app.RunInTransaction(func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementReviewAuth)
		if err != nil {
			return err
		}
		outLine, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, outPublicID)
		if err != nil {
			return err
		}
		inLine, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, inPublicID)
		if err != nil {
			return err
		}
		for _, line := range []*core.Record{outLine, inLine} {
			if err := requireCommittedStatementLine(txApp, tenant.Company.Id, line); err != nil {
				return err
			}
			if line.GetString("created_journal_entry") != "" || line.GetString("matched_journal_line") != "" {
				return fmt.Errorf("%w: a selected statement line is already on the books", ErrBankStatementImportConflict)
			}
			status := line.GetString("match_status")
			if status != StatementLineMatchStatusUnmatched && status != StatementLineMatchStatusSuggested {
				return fmt.Errorf("%w: a selected statement line is not in review", ErrBankStatementImportConflict)
			}
		}
		outAmount := outLine.GetInt64("amount_cents")
		inAmount := inLine.GetInt64("amount_cents")
		if outAmount >= 0 || inAmount <= 0 || outAmount != -inAmount {
			return fmt.Errorf("%w: transfer legs must be equal and opposite", ErrInvalidDocument)
		}
		outAccount, err := txApp.FindRecordById(CollectionAccounts, outLine.GetString("account"))
		if err != nil {
			return err
		}
		inAccount, err := txApp.FindRecordById(CollectionAccounts, inLine.GetString("account"))
		if err != nil {
			return err
		}
		if outAccount.Id == inAccount.Id {
			return fmt.Errorf("%w: transfer legs must use different accounts", ErrInvalidDocument)
		}
		if currencyKey(outAccount.GetString("currency_code")) != currencyKey(inAccount.GetString("currency_code")) {
			return fmt.Errorf("%w: cross-currency statement transfers need the transfer form", ErrInvalidDocument)
		}
		rec, err := saveTransferInTx(txApp, tenant, TransferInput{
			FromAccountID:   outAccount.GetInt64("public_id"),
			ToAccountID:     inAccount.GetInt64("public_id"),
			TransferDate:    outLine.GetString("txn_date"),
			FromAmountCents: Cents(-outAmount),
			ToAmountCents:   Cents(inAmount),
			Memo:            strings.TrimSpace(outLine.GetString("description")),
		})
		if err != nil {
			return err
		}
		if _, err := postTransferInTx(ctx, txApp, tenant, rec); err != nil {
			return err
		}
		result, err = loadTransferResultInTx(txApp, rec)
		if err != nil {
			return err
		}
		entry, err := txApp.FindRecordById(CollectionJournalEntries, rec.GetString("journal_entry"))
		if err != nil {
			return err
		}
		entryPubID := entry.GetInt64("public_id")
		outJournalLine, err := txApp.FindFirstRecordByFilter(CollectionJournalLines,
			"company = {:company} && journal_entry = {:entry} && account = {:account}",
			dbx.Params{"company": tenant.Company.Id, "entry": entry.Id, "account": outAccount.Id})
		if err != nil {
			return err
		}
		inJournalLine, err := txApp.FindFirstRecordByFilter(CollectionJournalLines,
			"company = {:company} && journal_entry = {:entry} && account = {:account}",
			dbx.Params{"company": tenant.Company.Id, "entry": entry.Id, "account": inAccount.Id})
		if err != nil {
			return err
		}
		now := time.Now().UTC()
		for _, pair := range []struct {
			line *core.Record
			jl   *core.Record
			acc  *core.Record
		}{
			{outLine, outJournalLine, outAccount},
			{inLine, inJournalLine, inAccount},
		} {
			pair.line.Set("created_journal_entry", entry.Id)
			pair.line.Set("matched_journal_line", pair.jl.Id)
			pair.line.Set("match_status", StatementLineMatchStatusCreated)
			if pair.line.GetString("suggested_account") == "" {
				pair.line.Set("suggested_account", pair.acc.Id)
			}
			if err := txApp.Save(pair.line); err != nil {
				return err
			}
		}
		if err := writeBankStatementAudit(txApp, tenant, now, auditResourceBankStatementLine, "bank_statement_line.transfer_paired", outLine.Id,
			map[string]any{"in_line_id": inLine.GetInt64("public_id"), "entry_id": entryPubID, "transfer_id": result.ID}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return TransferResult{}, err
	}
	return result, nil
}

func requireCommittedStatementLine(app core.App, companyID string, line *core.Record) error {
	importRec, err := app.FindRecordById(CollectionBankStatementImports, line.GetString("bank_statement_import"))
	if err != nil || importRec.GetString("company") != companyID {
		return ErrBankStatementLineNotFound
	}
	if strings.TrimSpace(importRec.GetString("status")) != BankStatementImportStatusCommitted {
		return fmt.Errorf("%w: the statement import must be committed first", ErrBankStatementImportConflict)
	}
	return nil
}

func statementLineInReview(line *core.Record) bool {
	status := line.GetString("match_status")
	return (status == StatementLineMatchStatusUnmatched || status == StatementLineMatchStatusSuggested) &&
		line.GetString("created_journal_entry") == "" && line.GetString("matched_journal_line") == ""
}

func recordIDByPublicID(app core.App, collection string, publicID int64) string {
	record, err := app.FindFirstRecordByFilter(collection, "public_id = {:id}", dbx.Params{"id": publicID})
	if err != nil {
		return ""
	}
	return record.Id
}

// BankStatementBillSuggestionInput points one review line at a single open bill
// or at an explicit set of open-bill allocations. Recording the line later
// reads the stored suggestion, exactly like Laravel's lineBill/allocations
// picker. BillID and Allocations are mutually exclusive.
type BankStatementBillSuggestionInput struct {
	StatementLineID int64                         `json:"statement_line_id"`
	BillID          *int64                        `json:"bill_id,omitempty"`
	Allocations     []BankStatementBillAllocation `json:"bill_allocations,omitempty"`
}

// SetBankStatementLineBillSuggestion stores the chosen open bill(s) on a
// reviewable outflow. It never posts anything and never changes the payee.
func (s *Service) SetBankStatementLineBillSuggestion(ctx context.Context, actor *access.Principal, companyID string, input BankStatementBillSuggestionInput) (BankStatementLineResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementLineResult{}, access.ErrInvalidActor
	}
	if input.BillID != nil && len(input.Allocations) > 0 {
		return BankStatementLineResult{}, fmt.Errorf("%w: choose one bill or a set of allocations, not both", ErrInvalidBankStatementImport)
	}
	var out BankStatementLineResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if err != nil {
			return err
		}
		line, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, input.StatementLineID)
		if err != nil {
			return err
		}
		if err := requireCommittedStatementLine(txApp, tenant.Company.Id, line); err != nil {
			return err
		}
		if line.GetString("created_journal_entry") != "" || line.GetString("matched_journal_line") != "" {
			return fmt.Errorf("%w: the statement line is already on the books", ErrBankStatementImportConflict)
		}
		status := line.GetString("match_status")
		if status != StatementLineMatchStatusUnmatched && status != StatementLineMatchStatusSuggested {
			return fmt.Errorf("%w: the statement line is not in review", ErrBankStatementImportConflict)
		}
		amount := line.GetInt64("amount_cents")
		if amount >= 0 {
			return fmt.Errorf("%w: only an outflow can pay a bill", ErrInvalidBankStatementImport)
		}
		target := Cents(-amount)
		contactRecID := strings.TrimSpace(line.GetString("suggested_contact"))
		line.Set("suggested_bill", "")
		line.Set("suggested_bill_allocations", nil)
		if input.BillID != nil {
			bill, err := findBillForStatementSuggestion(txApp, tenant.Company.Id, *input.BillID, contactRecID, target)
			if err != nil {
				return err
			}
			line.Set("suggested_bill", bill.Id)
		} else if len(input.Allocations) > 0 {
			if len(input.Allocations) > v1BankingMaxLines {
				return fmt.Errorf("%w: too many bill allocations", ErrInvalidBankStatementImport)
			}
			seen := map[int64]bool{}
			var total Cents
			for _, alloc := range input.Allocations {
				if alloc.BillID <= 0 || alloc.AmountCents <= 0 {
					return fmt.Errorf("%w: each bill allocation needs a positive amount", ErrInvalidBankStatementImport)
				}
				if seen[alloc.BillID] {
					return fmt.Errorf("%w: bill %d appears twice in the allocation", ErrInvalidBankStatementImport, alloc.BillID)
				}
				seen[alloc.BillID] = true
				if _, err := findBillForStatementSuggestion(txApp, tenant.Company.Id, alloc.BillID, contactRecID, target); err != nil {
					return err
				}
				total, err = total.Add(alloc.AmountCents)
				if err != nil {
					return err
				}
			}
			if total != target {
				return fmt.Errorf("%w: the bill amounts must add up to the transaction total", ErrInvalidBankStatementImport)
			}
			line.Set("suggested_bill_allocations", input.Allocations)
		}
		if strings.TrimSpace(line.GetString("suggestion_source")) == "" {
			line.Set("suggestion_source", StatementSuggestionSourceUser)
		}
		if err := txApp.Save(line); err != nil {
			return err
		}
		out, err = buildBankStatementLineResult(txApp, tenant.Company.Id,
			lookupRecordPublicID(txApp, CollectionBankStatementImports, line.GetString("bank_statement_import")),
			lookupRecordPublicID(txApp, CollectionAccounts, line.GetString("account")), line)
		return err
	})
	return out, err
}

func findBillForStatementSuggestion(txApp core.App, companyID string, billPublicID int64, contactRecID string, target Cents) (*core.Record, error) {
	bill, err := findCompanyRecordByPublicID(txApp, CollectionBills, companyID, billPublicID)
	if err != nil || isRecordSoftDeleted(bill) {
		return nil, fmt.Errorf("%w: bill %d was not found", ErrInvalidBankStatementImport, billPublicID)
	}
	if contactRecID != "" && bill.GetString("contact") != contactRecID {
		return nil, fmt.Errorf("%w: bill %d belongs to a different payee", ErrInvalidBankStatementImport, billPublicID)
	}
	switch bill.GetString("status") {
	case "posted", "partial":
	default:
		return nil, fmt.Errorf("%w: bill %s cannot receive payment", ErrInvalidBankStatementImport, bill.GetString("bill_no"))
	}
	open, _, err := billOpenBalanceCentsInTx(txApp, companyID, bill)
	if err != nil {
		return nil, err
	}
	if open <= 0 {
		return nil, fmt.Errorf("%w: bill %s has no open balance", ErrInvalidBankStatementImport, bill.GetString("bill_no"))
	}
	return bill, nil
}

// BankStatementSplitLineInput is one category part of a split statement line.
// AmountCents is the part's gross; when a tax code is present it is
// tax-inclusive, exactly like a single-line Add.
type BankStatementSplitLineInput struct {
	AccountID          int64  `json:"account_id"`
	ContactID          *int64 `json:"contact_id,omitempty"`
	AmountCents        Cents  `json:"amount_cents"`
	Description        string `json:"description,omitempty"`
	TaxCodeID          *int64 `json:"tax_code_id,omitempty"`
	SecondaryTaxCodeID *int64 `json:"secondary_tax_code_id,omitempty"`
}

// BankStatementLineSplitInput splits one reviewable line across categories.
type BankStatementLineSplitInput struct {
	StatementLineID int64                         `json:"statement_line_id"`
	ContactID       *int64                        `json:"contact_id,omitempty"`
	Splits          []BankStatementSplitLineInput `json:"splits"`
	ConfirmWarnings bool                          `json:"confirm_warnings,omitempty"`
}

// BankStatementSplitResult is the posted outcome of a split.
type BankStatementSplitResult struct {
	Line              BankStatementLineResult `json:"line"`
	JournalEntryID    int64                   `json:"journal_entry_id"`
	JournalEntryNo    string                  `json:"journal_entry_no"`
	BankJournalLineID int64                   `json:"bank_journal_line_id"`
	ExpenseID         *int64                  `json:"expense_id,omitempty"`
	DepositID         *int64                  `json:"deposit_id,omitempty"`
	EntryDate         string                  `json:"entry_date"`
	AmountCents       Cents                   `json:"amount_cents"`
}

// SplitBankStatementLine posts one review line as a multi-line expense
// (outflow) or deposit (inflow). Tax-coded parts are tax-inclusive. The split
// sums must equal the statement total exactly and every part must be positive.
func (s *Service) SplitBankStatementLine(ctx context.Context, actor *access.Principal, companyID string, input BankStatementLineSplitInput) (BankStatementSplitResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return BankStatementSplitResult{}, access.ErrInvalidActor
	}
	var out BankStatementSplitResult
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if err != nil {
			return err
		}
		line, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, input.StatementLineID)
		if err != nil {
			return err
		}
		linePubID, err := int64FromRecord(line, "public_id")
		if err != nil {
			return err
		}
		if err := requireCommittedStatementLine(txApp, tenant.Company.Id, line); err != nil {
			return err
		}
		if line.GetString("created_journal_entry") != "" || line.GetString("matched_journal_line") != "" {
			return fmt.Errorf("%w: this line has already been added to the books", ErrBankStatementImportConflict)
		}
		status := line.GetString("match_status")
		if status != StatementLineMatchStatusUnmatched && status != StatementLineMatchStatusSuggested {
			return fmt.Errorf("%w: the statement line is not in review", ErrBankStatementImportConflict)
		}
		rawAmount := line.GetInt64("amount_cents")
		if rawAmount == 0 {
			return fmt.Errorf("%w: a zero statement line cannot be split", ErrInvalidBankStatementImport)
		}
		target := Cents(rawAmount)
		if target < 0 {
			target = -target
		}
		if len(input.Splits) == 0 || len(input.Splits) > v1BankingMaxLines {
			return fmt.Errorf("%w: a split needs between 1 and %d lines", ErrInvalidBankStatementImport, v1BankingMaxLines)
		}
		txnDate, err := ParseDateOnly(strings.TrimSpace(line.GetString("txn_date")))
		if err != nil {
			return fmt.Errorf("%w: invalid statement line date", ErrInvalidBankStatementImport)
		}
		if _, err := checkPeriodDates(tenant.Company, []DateOnly{txnDate}, input.ConfirmWarnings); err != nil {
			return err
		}

		bankAcc, err := txApp.FindRecordById(CollectionAccounts, line.GetString("account"))
		if err != nil || bankAcc.GetString("company") != tenant.Company.Id {
			return fmt.Errorf("%w: statement account is unavailable", ErrBankStatementImportConflict)
		}
		bankPubID := bankAcc.GetInt64("public_id")

		contactRecID := ""
		if input.ContactID != nil {
			cRec, cErr := findCompanyContactByPublicID(txApp, tenant.Company.Id, *input.ContactID)
			if cErr != nil {
				return fmt.Errorf("%w: that contact no longer exists — choose another", ErrInvalidBankStatementImport)
			}
			contactRecID = cRec.Id
		}
		var contactRec *core.Record
		if contactRecID != "" {
			contactRec, err = txApp.FindRecordById(CollectionContacts, contactRecID)
			if err != nil || contactRec.GetString("company") != tenant.Company.Id {
				return fmt.Errorf("%w: that contact no longer exists — choose another", ErrInvalidBankStatementImport)
			}
		}

		memo := strings.TrimSpace(line.GetString("description"))
		if memo == "" {
			memo = defaultBankStatementRecordMemo
		}
		var total Cents
		type resolvedSplit struct {
			account      *core.Record
			contactRec   *core.Record
			description  string
			gross        Cents
			primaryTax   *core.Record
			secondaryTax *core.Record
		}
		resolved := make([]resolvedSplit, 0, len(input.Splits))
		for i, split := range input.Splits {
			if split.AmountCents <= 0 {
				return fmt.Errorf("%w: each split amount must be greater than zero", ErrInvalidBankStatementImport)
			}
			total, err = total.Add(split.AmountCents)
			if err != nil {
				return err
			}
			account, err := resolveRecordStatementCategoryAccountInTx(txApp, tenant.Company.Id, split.AccountID)
			if err != nil {
				return err
			}
			if account.Id == bankAcc.Id {
				return fmt.Errorf("%w: choose a category other than the bank account itself", ErrInvalidBankStatementImport)
			}
			if err := validateExpenseLineAccountCurrency(normalizedCompanyHomeCurrency(tenant.Company), effectiveAccountCurrency(tenant.Company, bankAcc), account); err != nil {
				return mapExpenseRecordError(err)
			}
			var primary, secondary *core.Record
			if rawAmount < 0 {
				primary, secondary, err = resolveRecordStatementPurchaseTaxCodesInTx(txApp, tenant.Company.Id, split.TaxCodeID, split.SecondaryTaxCodeID)
				if err != nil {
					return err
				}
			}
			var splitContact *core.Record
			if split.ContactID != nil {
				splitContact, err = findCompanyContactByPublicID(txApp, tenant.Company.Id, *split.ContactID)
				if err != nil {
					return fmt.Errorf("%w: split contact %d was not found", ErrInvalidBankStatementImport, i+1)
				}
			}
			if splitContact == nil {
				splitContact = contactRec
			}
			description := strings.TrimSpace(split.Description)
			if description == "" {
				description = memo
			}
			resolved = append(resolved, resolvedSplit{
				account: account, contactRec: splitContact, description: description,
				gross: split.AmountCents, primaryTax: primary, secondaryTax: secondary,
			})
		}
		if total != target {
			return fmt.Errorf("%w: split amounts must add up to the transaction total", ErrInvalidBankStatementImport)
		}

		nowUTC := time.Now().UTC()
		var journalEntryRec *core.Record
		var bankJournalLineRec *core.Record
		var expenseID, depositID *int64
		if rawAmount < 0 {
			expenseLines := make([]expenseLineSaveInput, 0, len(resolved))
			for _, part := range resolved {
				var primaryID, secondaryID *int64
				if part.primaryTax != nil {
					id := part.primaryTax.GetInt64("public_id")
					primaryID = &id
				}
				if part.secondaryTax != nil {
					id := part.secondaryTax.GetInt64("public_id")
					secondaryID = &id
				}
				expenseLines = append(expenseLines, expenseLineSaveInput{
					AccountID: part.account.GetInt64("public_id"), Description: part.description,
					AmountCents: part.gross, TaxCodeID: primaryID, SecondaryTaxCodeID: secondaryID,
					AmountIncludesTax: primaryID != nil,
				})
			}
			payeeName := memo
			if contactRec != nil {
				payeeName = contactRec.GetString("display_name")
			}
			expenseRec, _, err := saveExpenseInTx(txApp, tenant, expenseSaveInput{
				PaymentAccountID: bankPubID,
				Reference:        truncateRunes(strings.TrimSpace(line.GetString("reference")), bankStatementRecordReferenceMaxRunes),
				ExpenseDate:      string(txnDate),
				PayeeContactID:   optionalPublicID(contactRec),
				PayeeName:        payeeName,
				Memo:             memo,
				Lines:            expenseLines,
			}, nil)
			if err != nil {
				return mapExpenseRecordError(err)
			}
			posted, err := postExpenseInTx(ctx, txApp, tenant, expenseRec, expensePostOptions{
				nowUTC: nowUTC, writeJournalOutbox: true,
			})
			if err != nil {
				return mapExpenseRecordError(err)
			}
			journalEntryRec = posted.JournalEntryRec
			bankJournalLineRec = posted.BankJournalLineRec
			id := posted.ExpensePublicID
			expenseID = &id
		} else {
			col, err := txApp.FindCollectionByNameOrId(CollectionDeposits)
			if err != nil {
				return err
			}
			pubID, err := NextSequence(txApp, "deposits.public_id")
			if err != nil {
				return err
			}
			seq, err := NextSequence(txApp, "company:"+tenant.Company.Id+":deposit_no")
			if err != nil {
				return err
			}
			dep := core.NewRecord(col)
			dep.Set("public_id", pubID)
			dep.Set("company", tenant.Company.Id)
			dep.Set("bank_account", bankAcc.Id)
			dep.Set("deposit_no", fmt.Sprintf("DEP-%06d", seq))
			dep.Set("deposit_date", string(txnDate))
			dep.Set("amount_cents", int64(target))
			dep.Set("memo", memo)
			dep.Set("status", "draft")
			if err := txApp.Save(dep); err != nil {
				return err
			}
			lineCol, err := txApp.FindCollectionByNameOrId(CollectionDepositLines)
			if err != nil {
				return err
			}
			for i, part := range resolved {
				lPub, err := NextSequence(txApp, "deposit_lines.public_id")
				if err != nil {
					return err
				}
				lr := core.NewRecord(lineCol)
				lr.Set("public_id", lPub)
				lr.Set("company", tenant.Company.Id)
				lr.Set("deposit", dep.Id)
				lr.Set("account", part.account.Id)
				if part.contactRec != nil {
					lr.Set("contact", part.contactRec.Id)
				}
				lr.Set("description", part.description)
				lr.Set("amount_cents", int64(part.gross))
				lr.Set("line_order", i)
				if err := txApp.Save(lr); err != nil {
					return err
				}
			}
			jePubID, err := postDraftDepositInTx(ctx, txApp, tenant, dep)
			if err != nil {
				return err
			}
			journalEntryRec, err = txApp.FindFirstRecordByFilter(CollectionJournalEntries,
				"company = {:company} && public_id = {:id}",
				dbx.Params{"company": tenant.Company.Id, "id": jePubID})
			if err != nil {
				return err
			}
			bankJournalLineRec, err = txApp.FindFirstRecordByFilter(CollectionJournalLines,
				"company = {:company} && journal_entry = {:entry} && account = {:account}",
				dbx.Params{"company": tenant.Company.Id, "entry": journalEntryRec.Id, "account": bankAcc.Id})
			if err != nil {
				return err
			}
			id := pubID
			depositID = &id
		}

		first := resolved[0]
		line.Set("suggested_account", first.account.Id)
		if contactRec != nil {
			line.Set("suggested_contact", contactRec.Id)
		}
		line.Set("suggested_bill", "")
		line.Set("suggested_bill_allocations", nil)
		if first.primaryTax != nil {
			line.Set("suggested_tax_code", first.primaryTax.Id)
		} else {
			line.Set("suggested_tax_code", "")
		}
		if first.secondaryTax != nil {
			line.Set("suggested_secondary_tax_code", first.secondaryTax.Id)
		} else {
			line.Set("suggested_secondary_tax_code", "")
		}
		line.Set("created_journal_entry", journalEntryRec.Id)
		line.Set("matched_journal_line", bankJournalLineRec.Id)
		line.Set("match_status", StatementLineMatchStatusCreated)
		line.Set("has_match_confidence", false)
		line.Set("match_confidence", 0)
		if status == StatementLineMatchStatusSuggested {
			line.Set("match_reason", "")
		}
		if strings.TrimSpace(line.GetString("suggestion_source")) == "" {
			line.Set("suggestion_source", StatementSuggestionSourceUser)
		}
		if err := txApp.Save(line); err != nil {
			return err
		}
		createdCount, err := countCreatedLinesOnImportInTx(txApp, tenant.Company.Id, line.GetString("bank_statement_import"))
		if err != nil {
			return err
		}
		impRec, err := txApp.FindRecordById(CollectionBankStatementImports, line.GetString("bank_statement_import"))
		if err != nil {
			return err
		}
		impRec.Set("created_count", createdCount)
		if err := txApp.Save(impRec); err != nil {
			return err
		}
		payload := map[string]any{
			"public_id": linePubID, "statement_line_id": linePubID,
			"journal_entry_id":     journalEntryRec.GetInt64("public_id"),
			"bank_journal_line_id": bankJournalLineRec.GetInt64("public_id"),
			"entry_date":           string(txnDate), "amount_cents": int64(rawAmount),
			"split_count": len(resolved),
		}
		if expenseID != nil {
			payload["expense_id"] = *expenseID
		}
		if depositID != nil {
			payload["deposit_id"] = *depositID
		}
		if err := writeBankStatementAudit(txApp, tenant, nowUTC, auditResourceBankStatementLine, "bank_statement_line.split", line.Id, payload); err != nil {
			return err
		}
		projected, err := buildBankStatementLineResult(txApp, tenant.Company.Id,
			lookupRecordPublicID(txApp, CollectionBankStatementImports, line.GetString("bank_statement_import")),
			lookupRecordPublicID(txApp, CollectionAccounts, line.GetString("account")), line)
		if err != nil {
			return err
		}
		out = BankStatementSplitResult{
			Line: projected, JournalEntryID: journalEntryRec.GetInt64("public_id"),
			JournalEntryNo:    journalEntryRec.GetString("entry_no"),
			BankJournalLineID: bankJournalLineRec.GetInt64("public_id"),
			ExpenseID:         expenseID, DepositID: depositID, EntryDate: string(txnDate), AmountCents: target,
		}
		return nil
	})
	return out, err
}

func optionalPublicID(rec *core.Record) *int64 {
	if rec == nil {
		return nil
	}
	id := rec.GetInt64("public_id")
	return &id
}

// BulkCategorizeBankStatementLines posts several reviewable lines to one
// category in a single all-or-nothing transaction. A line that is no longer
// reviewable rolls the whole batch back, matching Laravel
// BulkCategorizeStatementLines.
func (s *Service) BulkCategorizeBankStatementLines(ctx context.Context, actor *access.Principal, companyID string, lineIDs []int64, accountID int64, contactID *int64) (int, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	const maxBulkLines = 200
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(lineIDs))
	for _, id := range lineIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		if len(ids) == maxBulkLines {
			break
		}
	}
	if len(ids) == 0 {
		return 0, nil
	}
	count := 0
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if err != nil {
			return err
		}
		for _, id := range ids {
			line, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, id)
			if err != nil {
				return err
			}
			// A line accepted in another tab is skipped, not posted twice.
			if !statementLineInReview(line) {
				continue
			}
			_, err = recordBankStatementLineInTx(ctx, txApp, tenant, BankStatementLineRecordInput{
				StatementLineID: id, AccountID: accountID, ContactID: contactID,
			}, time.Now().UTC())
			if err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}

// SetBankStatementLinesExcluded excludes or restores several review lines in
// one transaction, matching Laravel BulkSetStatementLineStatus.
func (s *Service) SetBankStatementLinesExcluded(ctx context.Context, actor *access.Principal, companyID string, lineIDs []int64, excluded bool) (int, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return 0, access.ErrInvalidActor
	}
	seen := map[int64]bool{}
	ids := make([]int64, 0, len(lineIDs))
	for _, id := range lineIDs {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	count := 0
	err := s.runV1Tx(ctx, func(txApp core.App) error {
		tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, bankStatementImportWriteAuthOptions)
		if err != nil {
			return err
		}
		for _, id := range ids {
			line, err := findBankStatementLineByPublicID(txApp, tenant.Company.Id, id)
			if err != nil {
				return err
			}
			if err := requireCommittedStatementLine(txApp, tenant.Company.Id, line); err != nil {
				return err
			}
			status := line.GetString("match_status")
			if excluded {
				if !statementLineInReview(line) {
					continue
				}
				line.Set("match_status", StatementLineMatchStatusIgnored)
			} else {
				if status != StatementLineMatchStatusIgnored || line.GetString("created_journal_entry") != "" {
					continue
				}
				line.Set("match_status", StatementLineMatchStatusUnmatched)
				line.Set("match_reason", "")
				line.Set("has_match_confidence", false)
				line.Set("match_confidence", 0)
			}
			if err := txApp.Save(line); err != nil {
				return err
			}
			count++
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return count, nil
}
