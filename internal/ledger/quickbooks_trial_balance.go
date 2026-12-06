package ledger

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"ganigeorgiev.com/pocketbase/dbx"
	"ganigeorgiev.com/pocketbase/pocketbase/core"
	"github.com/compdani/lineledger/internal/access"
	"github.com/compdani/lineledger/internal/quickbooks"
)

const (
	openingBalanceEquityName    = "Opening Balance Equity"
	openingBalanceNetAssetsName = "Opening Balance Net Assets"
	// openingBalEquityName is QuickBooks Desktop's own name for the account,
	// kept when a backup's chart replaces the starting chart.
	openingBalEquityName = "Opening Bal Equity"

	openingTrialBalanceSourceKind = "opening_balance"
	openingTrialBalanceEntryMemo  = "Opening trial balance — carried over from QuickBooks"
	openingTrialBalancePlugMemo   = "Opening Balance Equity (plug to balance TB)"
)

// QuickBooksTrialBalanceRow is one normalized row from an opening trial balance
// CSV, ready for PreviewQuickBooksTrialBalance or CommitQuickBooksTrialBalance.
type QuickBooksTrialBalanceRow struct {
	Row         int    `json:"row"`
	AccountCode string `json:"account_code"`
	DebitCents  int64  `json:"debit_cents"`
	CreditCents int64  `json:"credit_cents"`
}

// QuickBooksTrialBalancePreviewRow matches TrialBalanceImporter preview rows.
type QuickBooksTrialBalancePreviewRow struct {
	Row    int    `json:"row"`
	Code   string `json:"code"`
	Name   string `json:"name"`
	Debit  string `json:"debit"`
	Credit string `json:"credit"`
}

// QuickBooksTrialBalanceSummary matches TrialBalanceImporter::$summary.
type QuickBooksTrialBalanceSummary struct {
	Rows             int   `json:"rows"`
	Accepted         int   `json:"accepted"`
	TotalDebitCents  int64 `json:"total_debit_cents"`
	TotalCreditCents int64 `json:"total_credit_cents"`
	PlugCents        int64 `json:"plug_cents"`
}

// QuickBooksTrialBalanceResult is the outcome of PreviewQuickBooksTrialBalance
// or CommitQuickBooksTrialBalance.
type QuickBooksTrialBalanceResult struct {
	DryRun      bool                               `json:"is_dry_run"`
	PreviewRows []QuickBooksTrialBalancePreviewRow `json:"preview_rows"`
	Errors      []quickbooks.Diagnostic            `json:"errors"`
	CreatedIDs  []int64                            `json:"created_ids"`
	Summary     QuickBooksTrialBalanceSummary      `json:"summary"`
}

// OK reports whether the preview or commit produced no diagnostics.
func (r QuickBooksTrialBalanceResult) OK() bool {
	return len(r.Errors) == 0
}

// HasErrors reports whether the preview or commit recorded any diagnostics.
func (r QuickBooksTrialBalanceResult) HasErrors() bool {
	return !r.OK()
}

// PreviewQuickBooksTrialBalance evaluates opening trial balance rows against
// the company's chart of accounts without writing any records.
func (s *Service) PreviewQuickBooksTrialBalance(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	rows []QuickBooksTrialBalanceRow,
) (QuickBooksTrialBalanceResult, error) {
	return s.runQuickBooksTrialBalance(ctx, actor, companyID, conversionDate, rows, false)
}

// CommitQuickBooksTrialBalance posts one balanced opening trial balance journal
// dated on conversionDate, with any net imbalance plugged to Opening Balance
// Equity (or Opening Balance Net Assets for non-profit charts).
func (s *Service) CommitQuickBooksTrialBalance(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	rows []QuickBooksTrialBalanceRow,
) (QuickBooksTrialBalanceResult, error) {
	return s.runQuickBooksTrialBalance(ctx, actor, companyID, conversionDate, rows, true)
}

func (s *Service) runQuickBooksTrialBalance(
	ctx context.Context,
	actor *access.Principal,
	companyID string,
	conversionDate string,
	rows []QuickBooksTrialBalanceRow,
	commit bool,
) (QuickBooksTrialBalanceResult, error) {
	if s == nil || s.app == nil || s.authorizer == nil {
		return QuickBooksTrialBalanceResult{}, access.ErrInvalidActor
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return QuickBooksTrialBalanceResult{}, err
		}
	}

	parsedDate, err := ParseDateOnly(strings.TrimSpace(conversionDate))
	if err != nil {
		return QuickBooksTrialBalanceResult{}, fmt.Errorf("%w: invalid conversion date %q", ErrInvalidCommand, conversionDate)
	}
	if len(rows) > QuickBooksChartMaxRows {
		return QuickBooksTrialBalanceResult{}, fmt.Errorf("%w: trial balance exceeds maximum of %d rows", ErrInvalidCommand, QuickBooksChartMaxRows)
	}

	var lastErr error
	for attempt := 0; attempt < maxTxRetryAttempts; attempt++ {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return QuickBooksTrialBalanceResult{}, err
			}
		}

		var result QuickBooksTrialBalanceResult
		txErr := s.app.RunInTransaction(func(txApp core.App) error {
			var err error
			result, err = s.runQuickBooksTrialBalanceInTx(ctx, txApp, actor, companyID, parsedDate, rows, commit)
			return err
		})
		if txErr == nil {
			return result, nil
		}
		if isBusyError(txErr) || errors.Is(txErr, errRetryableTxRace) {
			lastErr = txErr
			backoff := time.Duration(attempt%5+1) * time.Millisecond
			if ctx != nil {
				timer := time.NewTimer(backoff)
				select {
				case <-ctx.Done():
					timer.Stop()
					return QuickBooksTrialBalanceResult{}, ctx.Err()
				case <-timer.C:
				}
			} else {
				time.Sleep(backoff)
			}
			continue
		}
		return QuickBooksTrialBalanceResult{}, txErr
	}
	return QuickBooksTrialBalanceResult{}, fmt.Errorf("quickbooks trial balance import exhausted retries: %w", lastErr)
}

func (s *Service) runQuickBooksTrialBalanceInTx(
	ctx context.Context,
	txApp core.App,
	actor *access.Principal,
	companyID string,
	conversionDate DateOnly,
	rows []QuickBooksTrialBalanceRow,
	commit bool,
) (QuickBooksTrialBalanceResult, error) {
	tenant, err := s.authorizer.AuthorizeInTx(txApp, actor, companyID, quickBooksImportAuthorization(postingAuthOptions))
	if err != nil {
		return QuickBooksTrialBalanceResult{}, err
	}

	res := QuickBooksTrialBalanceResult{
		DryRun:      !commit,
		PreviewRows: make([]QuickBooksTrialBalancePreviewRow, 0),
		Errors:      make([]quickbooks.Diagnostic, 0),
		CreatedIDs:  make([]int64, 0),
		Summary: QuickBooksTrialBalanceSummary{
			Rows: len(rows),
		},
	}

	obeRec, err := findOpeningBalanceEquityAccount(txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksTrialBalanceResult{}, err
	}
	if obeRec == nil {
		res.Errors = append(res.Errors, quickbooks.Diagnostic{
			Row:     0,
			Message: "Missing 'Opening Balance Equity' account.",
		})
		return res, nil
	}

	accountByCode, err := loadCompanyActiveAccountsByCode(ctx, txApp, tenant.Company.Id)
	if err != nil {
		return QuickBooksTrialBalanceResult{}, err
	}

	type acceptedTBRow struct {
		record *core.Record
		pubID  int64
		code   string
		name   string
		debit  Cents
		credit Cents
	}
	accepted := make([]acceptedTBRow, 0, len(rows))
	var totalDebit, totalCredit int64

	for i, row := range rows {
		rowNum := row.Row
		if rowNum <= 0 {
			rowNum = i + 2
		}
		code := strings.TrimSpace(row.AccountCode)
		debit := row.DebitCents
		credit := row.CreditCents

		if code == "" {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: "account_code is required.",
			})
			continue
		}

		if debit == 0 && credit == 0 {
			continue
		}

		if debit < 0 || credit < 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: "debit and credit values must be non-negative.",
			})
			continue
		}

		if debit != 0 && credit != 0 {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: "a row cannot have both debit and credit values.",
			})
			continue
		}

		if debit > int64(MaxSafeCents) || credit > int64(MaxSafeCents) {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: "amount exceeds supported cent range.",
			})
			continue
		}

		acc, ok := accountByCode[code]
		if !ok {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Account code '%s' not found.", code),
			})
			continue
		}

		subtype := strings.TrimSpace(acc.GetString("subtype"))
		name := acc.GetString("name")
		if blockedLabel, blocked := trialBalanceBlockedSubtypeLabel(subtype); blocked {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Account '%s' is a %s control account — its balance must come from sub-ledger imports (AR, AP, Inventory), not the trial balance.", name, blockedLabel),
			})
			continue
		}

		if strings.Contains(strings.ToLower(name), "accumulated depreciation") {
			res.Errors = append(res.Errors, quickbooks.Diagnostic{
				Row:     rowNum,
				Message: fmt.Sprintf("Account '%s' should be populated via the Fixed Assets import, not the trial balance.", name),
			})
			continue
		}

		pubID, err := int64FromRecord(acc, "public_id")
		if err != nil {
			return QuickBooksTrialBalanceResult{}, fmt.Errorf("read account public_id: %w", err)
		}

		nextDebit, err := addInt64Checked(totalDebit, debit)
		if err != nil || nextDebit > int64(MaxSafeCents) {
			return QuickBooksTrialBalanceResult{}, ErrAmountRange
		}
		nextCredit, err := addInt64Checked(totalCredit, credit)
		if err != nil || nextCredit > int64(MaxSafeCents) {
			return QuickBooksTrialBalanceResult{}, ErrAmountRange
		}
		totalDebit = nextDebit
		totalCredit = nextCredit

		accepted = append(accepted, acceptedTBRow{
			record: acc,
			pubID:  pubID,
			code:   code,
			name:   name,
			debit:  Cents(debit),
			credit: Cents(credit),
		})

		debitLabel := ""
		if debit > 0 {
			debitLabel = quickbooks.FormatCentsLabel(debit)
		}
		creditLabel := ""
		if credit > 0 {
			creditLabel = quickbooks.FormatCentsLabel(credit)
		}
		res.PreviewRows = append(res.PreviewRows, QuickBooksTrialBalancePreviewRow{
			Row:    rowNum,
			Code:   code,
			Name:   name,
			Debit:  debitLabel,
			Credit: creditLabel,
		})
	}

	plug, err := subInt64Checked(totalDebit, totalCredit)
	if err != nil {
		return QuickBooksTrialBalanceResult{}, ErrAmountRange
	}
	res.Summary = QuickBooksTrialBalanceSummary{
		Rows:             len(rows),
		Accepted:         len(accepted),
		TotalDebitCents:  totalDebit,
		TotalCreditCents: totalCredit,
		PlugCents:        plug,
	}

	if !commit || len(res.Errors) > 0 || len(accepted) == 0 {
		return res, nil
	}

	if err := guardQuickBooksManualTargets(txApp, tenant.Company.Id); err != nil {
		return QuickBooksTrialBalanceResult{}, err
	}

	if _, err := checkPeriodDates(tenant.Company, []DateOnly{conversionDate}, true); err != nil {
		return QuickBooksTrialBalanceResult{}, err
	}

	obePubID, err := int64FromRecord(obeRec, "public_id")
	if err != nil {
		return QuickBooksTrialBalanceResult{}, fmt.Errorf("read opening balance equity public_id: %w", err)
	}

	accountsByPublicID := make(map[int64]*core.Record, len(accepted)+1)
	validatedLines := make([]validatedLine, 0, len(accepted)+1)

	for _, item := range accepted {
		accountsByPublicID[item.pubID] = item.record
		validatedLines = append(validatedLines, validatedLine{
			accountPublicID: item.pubID,
			debit:           item.debit,
			credit:          item.credit,
			memo:            truncateReplayText(fmt.Sprintf("TB: %s — %s", item.code, item.name), maxLongTextBytes),
		})
	}

	if plug != 0 {
		accountsByPublicID[obePubID] = obeRec
		var d, c Cents
		if plug < 0 {
			if -plug > int64(MaxSafeCents) {
				return QuickBooksTrialBalanceResult{}, ErrAmountRange
			}
			d = Cents(-plug)
		} else {
			if plug > int64(MaxSafeCents) {
				return QuickBooksTrialBalanceResult{}, ErrAmountRange
			}
			c = Cents(plug)
		}
		validatedLines = append(validatedLines, validatedLine{
			accountPublicID: obePubID,
			debit:           d,
			credit:          c,
			memo:            openingTrialBalancePlugMemo,
		})
	}

	entry, err := postOpeningTrialBalanceInTx(txApp, tenant, conversionDate, openingTrialBalanceEntryMemo, "", validatedLines, accountsByPublicID)
	if err != nil {
		return QuickBooksTrialBalanceResult{}, err
	}
	res.CreatedIDs = append(res.CreatedIDs, entry.GetInt64("public_id"))
	return res, nil
}

func postOpeningTrialBalanceInTx(txApp core.App, tenant *access.AuthorizedTenant, conversionDate DateOnly, memo, openingStateID string, validatedLines []validatedLine, accountsByPublicID map[int64]*core.Record) (*core.Record, error) {
	if err := enforceCompanyLockDate(tenant.Company, conversionDate); err != nil {
		return nil, err
	}
	if err := ensureBalanced(validatedLines); err != nil {
		return nil, err
	}

	entryNo, err := nextJournalEntryNo(txApp, tenant.Company.Id)
	if err != nil {
		return nil, err
	}
	entryPublicID, err := NextSequence(txApp, SequenceScopePublicJournalEntries)
	if err != nil {
		return nil, err
	}

	entriesCol, err := txApp.FindCollectionByNameOrId(CollectionJournalEntries)
	if err != nil {
		return nil, fmt.Errorf("load %s collection: %w", CollectionJournalEntries, err)
	}
	nowUTC := time.Now().UTC()

	entry := core.NewRecord(entriesCol)
	entry.Set("public_id", entryPublicID)
	entry.Set("company", tenant.Company.Id)
	entry.Set("entry_no", entryNo)
	entry.Set("entry_date", string(conversionDate))
	entry.Set("memo", memo)
	entry.Set("source_kind", openingTrialBalanceSourceKind)
	entry.Set("opening_balance_state", openingStateID)
	entry.Set("is_posted", true)
	entry.Set("posted_at", nowUTC)
	if staffID := staffUserID(tenant.Principal); staffID != "" {
		entry.Set("posted_by_user", staffID)
	}
	entry.Set("revision", int64(1))
	if err := txApp.Save(entry); err != nil {
		if isUniqueConstraintError(err) {
			return nil, fmt.Errorf("%w: %v", errRetryableTxRace, err)
		}
		return nil, fmt.Errorf("save opening trial balance entry: %w", err)
	}

	createdLines, err := createJournalLinesFromInput(txApp, tenant.Company.Id, entry, conversionDate, true, validatedLines, accountsByPublicID)
	if err != nil {
		return nil, err
	}

	accountsByID := accountsByRecordID(accountsByPublicID)
	deltas, err := computeDeltaFromStoredLines(createdLines, false)
	if err != nil {
		return nil, err
	}
	balancePlan, err := preflightAccountBalances(accountsByID, deltas)
	if err != nil {
		return nil, err
	}
	if err := applyAccountBalances(txApp, balancePlan); err != nil {
		return nil, err
	}

	// The setup wizard's synchronizer mutes model events. The QuickBooks
	// CSV importer runs the same posting with its observer events enabled.
	if openingStateID == "" {
		if err := writeImportedJournalDraftObservers(txApp, tenant, entry, createdLines); err != nil {
			return nil, err
		}
	}
	snap := snapshotJournalEntry(entry, createdLines, accountsByID)
	if err := writeAuditRow(txApp, tenant, nowUTC, auditActionPosted, entry.Id, snap); err != nil {
		return nil, err
	}
	postRes := Result{
		EntryID:  entryPublicID,
		EntryNo:  entryNo,
		Revision: 1,
		Posted:   true,
	}
	dedupeKey := fmt.Sprintf("%s:%s:%d:r1", auditActionPosted, tenant.Company.Id, entryPublicID)
	if err := writeOutboxRow(txApp, tenant, nowUTC, auditActionPosted, dedupeKey, entry, postRes, conversionDate); err != nil {
		return nil, err
	}

	return entry, nil
}

func findOpeningBalanceEquityAccount(txApp core.App, companyID string) (*core.Record, error) {
	records, err := txApp.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company} && subtype = 'equity' && deleted_at = '' && (name = {:n1} || name = {:n2} || name = {:n3})",
		"public_id",
		1,
		0,
		dbx.Params{
			"company": companyID,
			"n1":      openingBalanceEquityName,
			"n2":      openingBalanceNetAssetsName,
			"n3":      openingBalEquityName,
		},
	)
	if err != nil {
		return nil, fmt.Errorf("lookup opening balance equity account: %w", err)
	}
	if len(records) == 0 {
		return nil, nil
	}
	return records[0], nil
}

func loadCompanyActiveAccountsByCode(ctx context.Context, txApp core.App, companyID string) (map[string]*core.Record, error) {
	records, err := txApp.FindRecordsByFilter(
		CollectionAccounts,
		"company = {:company} && deleted_at = ''",
		"public_id",
		0,
		0,
		dbx.Params{"company": companyID},
	)
	if err != nil {
		return nil, fmt.Errorf("load company accounts: %w", err)
	}
	out := make(map[string]*core.Record, len(records))
	for _, rec := range records {
		if ctx != nil && ctx.Err() != nil {
			return nil, ctx.Err()
		}
		out[rec.GetString("code")] = rec
	}
	return out, nil
}

func trialBalanceBlockedSubtypeLabel(subtype string) (string, bool) {
	switch subtype {
	case string(quickbooks.SubtypeAccountsReceivable):
		return "Accounts Receivable", true
	case string(quickbooks.SubtypeAccountsPayable):
		return "Accounts Payable", true
	case string(quickbooks.SubtypeInventory):
		return "Inventory", true
	default:
		return "", false
	}
}
